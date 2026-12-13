package store

import (
	"context"
	"crypto/rand"
	"database/sql"
	_ "embed"
	"encoding/hex"
	"errors"
	"fmt"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"time"

	_ "modernc.org/sqlite"
)

//go:embed schema.sql
var schema string

var (
	ErrConflict        = errors.New("记录冲突")
	ErrUnavailable     = errors.New("场次无法报名")
	ErrPaymentMismatch = errors.New("支付信息与订单不一致")
)

type Store struct{ *sql.DB }

func Open(ctx context.Context, path, mode string) (*Store, error) {
	return openStore(ctx, path, mode, true)
}

func OpenExisting(ctx context.Context, path, mode string) (*Store, error) {
	return openStore(ctx, path, mode, false)
}

func sqliteFileURI(path string) url.URL {
	pathURL := filepath.ToSlash(path)
	if !strings.HasPrefix(pathURL, "/") {
		pathURL = "/" + pathURL
	}
	return url.URL{Scheme: "file", Path: pathURL}
}

func openStore(ctx context.Context, path, mode string, create bool) (*Store, error) {
	abs, err := filepath.Abs(path)
	if err != nil {
		return nil, err
	}
	flags := os.O_RDWR
	if create {
		if err = os.MkdirAll(filepath.Dir(abs), 0700); err != nil {
			return nil, err
		}
		flags |= os.O_CREATE
	}
	file, err := os.OpenFile(abs, flags, 0600)
	if err != nil {
		return nil, err
	}
	if err = file.Close(); err != nil {
		return nil, err
	}
	uri := sqliteFileURI(abs)
	q := uri.Query()
	q.Add("_pragma", "foreign_keys(ON)")
	q.Add("_pragma", "busy_timeout(5000)")
	q.Add("_pragma", "journal_mode(WAL)")
	q.Add("_pragma", "synchronous(FULL)")
	q.Set("_txlock", "immediate")
	if !create {
		q.Set("mode", "rw")
	}
	uri.RawQuery = q.Encode()
	db, err := sql.Open("sqlite", uri.String())
	if err != nil {
		return nil, err
	}
	// One connection keeps a transaction's seat/grade checks and writes serialized.
	db.SetMaxOpenConns(1)
	s := &Store{db}
	err = s.Transaction(ctx, func(tx *sql.Tx) error {
		if _, err := tx.ExecContext(ctx, schema); err != nil {
			return err
		}
		if _, err := tx.ExecContext(ctx, "INSERT INTO settings VALUES('payment_mode',?) ON CONFLICT DO NOTHING", mode); err != nil {
			return err
		}
		var stored string
		if err := tx.QueryRowContext(ctx, "SELECT value FROM settings WHERE key='payment_mode'").Scan(&stored); err != nil {
			return err
		}
		if stored != mode {
			return errors.New("支付模式与数据库不符，请为真实支付使用独立数据库")
		}
		// Pending orders from older versions need reconciliation after upgrading.
		_, err := tx.ExecContext(ctx, `INSERT OR IGNORE INTO payment_checks(order_id,due_at)
			SELECT id,created_at FROM orders WHERE provider='wechat' AND gateway_started=1 AND state='pending'`)
		return err
	})
	if err != nil {
		_ = db.Close()
		return nil, err
	}
	return s, nil
}

func (s *Store) Transaction(ctx context.Context, fn func(*sql.Tx) error) error {
	tx, err := s.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if err = fn(tx); err != nil {
		return err
	}
	return tx.Commit()
}
func ID(prefix string) string {
	var data [12]byte
	rand.Read(data[:])
	return prefix + strings.ToUpper(hex.EncodeToString(data[:]))
}

type User struct {
	ID                                               int64
	Username, Name, Email, StudentNo, Role, Password string
}

const userFields = "id,username,name,email,COALESCE(student_no,''),role,password_hash"

func scanUser(r interface{ Scan(...any) error }) (User, error) {
	var u User
	err := r.Scan(&u.ID, &u.Username, &u.Name, &u.Email, &u.StudentNo, &u.Role, &u.Password)
	return u, err
}
func (s *Store) UserByUsername(ctx context.Context, name string) (User, error) {
	return scanUser(s.QueryRowContext(ctx, "SELECT "+userFields+" FROM users WHERE username=?", name))
}
func (s *Store) UserByEmail(ctx context.Context, email string) (User, error) {
	return scanUser(s.QueryRowContext(ctx, "SELECT "+userFields+" FROM users WHERE email=?", email))
}
func (s *Store) SessionUser(ctx context.Context, hash string, now time.Time) (User, error) {
	return scanUser(s.QueryRowContext(ctx, "SELECT "+userFields+" FROM users WHERE id=(SELECT user_id FROM sessions WHERE token_hash=? AND expires_at>?)", hash, now.Unix()))
}
func (s *Store) CreateUser(ctx context.Context, u User) error {
	_, err := s.ExecContext(ctx, "INSERT INTO users(username,name,email,student_no,role,password_hash) VALUES(?,?,?,NULLIF(?,''),?,?)", u.Username, u.Name, u.Email, u.StudentNo, u.Role, u.Password)
	return err
}
func (s *Store) CreateSession(ctx context.Context, userID int64, expectedHash, sessionHash, previousHash string, expires time.Time) error {
	return s.Transaction(ctx, func(tx *sql.Tx) error {
		res, err := tx.ExecContext(ctx, "INSERT INTO sessions SELECT ?,id,? FROM users WHERE id=? AND password_hash=?", sessionHash, expires.Unix(), userID, expectedHash)
		if err = requireChange(res, err); err != nil || previousHash == "" {
			return err
		}
		_, err = tx.ExecContext(ctx, "DELETE FROM sessions WHERE token_hash=?", previousHash)
		return err
	})
}
func (s *Store) DeleteSession(ctx context.Context, hash string) error {
	_, err := s.ExecContext(ctx, "DELETE FROM sessions WHERE token_hash=?", hash)
	return err
}
func (s *Store) SaveReset(ctx context.Context, userID int64, hash string, now, expires time.Time) error {
	result, err := s.ExecContext(ctx, `INSERT INTO reset_tokens(token_hash,user_id,expires_at)
		SELECT ?,?,? WHERE (SELECT COUNT(*) FROM reset_tokens WHERE user_id=? AND expires_at>?)<3`,
		hash, userID, expires.Unix(), userID, now.Unix())
	return requireChange(result, err)
}

func (s *Store) RevokeResetToken(ctx context.Context, hash string) error {
	_, err := s.ExecContext(ctx, "DELETE FROM reset_tokens WHERE token_hash=?", hash)
	return err
}

func (s *Store) Reset(ctx context.Context, token, password string, now time.Time) (string, error) {
	var role string
	err := s.Transaction(ctx, func(tx *sql.Tx) error {
		var id int64
		if err := tx.QueryRowContext(ctx, `SELECT u.id,u.role FROM reset_tokens t JOIN users u ON u.id=t.user_id
			WHERE t.token_hash=? AND t.expires_at>?`, token, now.Unix()).Scan(&id, &role); err != nil {
			return err
		}
		if _, err := tx.ExecContext(ctx, "UPDATE users SET password_hash=? WHERE id=?", password, id); err != nil {
			return err
		}
		return revokeAccountAccess(ctx, tx, id)
	})
	return role, err
}
func (s *Store) CleanAuth(ctx context.Context, now time.Time) error {
	return s.Transaction(ctx, func(tx *sql.Tx) error {
		if _, err := tx.ExecContext(ctx, "DELETE FROM sessions WHERE expires_at<=?", now.Unix()); err != nil {
			return err
		}
		if _, err := tx.ExecContext(ctx, "DELETE FROM reset_tokens WHERE expires_at<=?", now.Unix()); err != nil {
			return err
		}
		_, err := tx.ExecContext(ctx, "DELETE FROM registration_codes WHERE expires_at<=?", now.Unix())
		return err
	})
}
func requireChange(r sql.Result, err error) error {
	if err != nil {
		return err
	}
	n, err := r.RowsAffected()
	if err != nil {
		return err
	}
	if n != 1 {
		return sql.ErrNoRows
	}
	return nil
}

type Exam struct {
	ID, Title, Region, Venue, Room string
	Starts, Ends, Opens, Closes    int64
	Capacity, Fee, Remaining       int
	Published, ClassID             int64
	ClassName                      string
}

const examFields = "e.id,e.title,e.region,e.venue,e.room,e.starts_at,e.ends_at,e.opens_at,e.closes_at,e.capacity,e.fee_cents,e.capacity-COALESCE(t.registered,0),COALESCE(e.published_at,0),COALESCE(sc.class_id,0),COALESCE(c.name,'')"
const fromExam = " FROM exams e LEFT JOIN exam_statistics t ON t.exam_id=e.id LEFT JOIN exam_class_scope sc ON sc.exam_id=e.id LEFT JOIN classes c ON c.id=sc.class_id AND c.teacher_id=e.teacher_id "

func scanExam(row interface{ Scan(...any) error }) (Exam, error) {
	var e Exam
	err := row.Scan(&e.ID, &e.Title, &e.Region, &e.Venue, &e.Room, &e.Starts, &e.Ends, &e.Opens, &e.Closes, &e.Capacity, &e.Fee, &e.Remaining, &e.Published, &e.ClassID, &e.ClassName)
	return e, err
}
func (s *Store) StudentExam(ctx context.Context, student int64, id string) (Exam, error) {
	return scanExam(s.QueryRowContext(ctx, "SELECT "+examFields+fromExam+"WHERE e.id=? AND "+studentExamAccess, id, student, student))
}

func (s *Store) CreateExam(ctx context.Context, teacher int64, e Exam) error {
	return s.Transaction(ctx, func(tx *sql.Tx) error {
		if e.ClassID == 0 {
			allowed, err := campusAuthority(ctx, tx, teacher)
			if err != nil {
				return err
			}
			if !allowed {
				return ErrExamScope
			}
		}
		_, err := tx.ExecContext(ctx, "INSERT INTO exams(id,teacher_id,title,region,venue,room,starts_at,ends_at,opens_at,closes_at,capacity,fee_cents) VALUES(?,?,?,?,?,?,?,?,?,?,?,?)",
			e.ID, teacher, e.Title, e.Region, e.Venue, e.Room, e.Starts, e.Ends, e.Opens, e.Closes, e.Capacity, e.Fee)
		if err != nil {
			return err
		}
		if e.ClassID != 0 {
			result, err := tx.ExecContext(ctx, `INSERT INTO exam_class_scope(exam_id,class_id)
				SELECT ?,c.id FROM classes c JOIN verified_classes v ON v.class_id=c.id WHERE c.id=? AND c.teacher_id=? AND `+activeClassTerm, e.ID, e.ClassID, teacher)
			if err = requireChange(result, err); errors.Is(err, sql.ErrNoRows) {
				return ErrExamScope
			} else if err != nil {
				return err
			}
		}
		if _, err = tx.ExecContext(ctx, "INSERT INTO authorized_exams VALUES(?)", e.ID); err != nil {
			return err
		}
		return grantExamOwner(ctx, tx, e.ID, teacher, time.Now())
	})
}

type ExamFilter struct {
	Search, Region, Venue     string
	From, Until, Now, Teacher int64
	Student                   int64
	Open                      bool
	Limit, Offset             int
}

func (s *Store) Exams(ctx context.Context, f ExamFilter) ([]Exam, int, error) {
	conditions := []string{"1=1"}
	var args []any
	add := func(where string, values ...any) {
		conditions = append(conditions, where)
		args = append(args, values...)
	}
	if f.Search != "" {
		add("(instr(e.title,?)>0 OR e.id=?)", f.Search, strings.ToUpper(f.Search))
	}
	if f.Region != "" {
		add("e.region=?", f.Region)
	}
	if f.Venue != "" {
		add("e.venue=?", f.Venue)
	}
	if f.From > 0 {
		add("e.starts_at>=? AND e.starts_at<?", f.From, f.Until)
	}
	if f.Teacher > 0 {
		add(teacherExamAccess, f.Teacher)
	}
	if f.Student > 0 {
		add(studentExamAccess, f.Student, f.Student)
	}
	if f.Open {
		available := "e.opens_at<=? AND e.closes_at>? AND COALESCE(t.registered,0)<e.capacity"
		if f.Student > 0 {
			add("("+available+" OR EXISTS (SELECT 1 FROM registrations r WHERE r.exam_id=e.id AND r.student_id=? AND r.state='pending'))", f.Now, f.Now, f.Student)
		} else {
			add(available, f.Now, f.Now)
		}
	}
	where := "WHERE " + strings.Join(conditions, " AND ")
	var count int
	if err := s.QueryRowContext(ctx, "SELECT count(*) "+fromExam+where, args...).Scan(&count); err != nil {
		return nil, 0, err
	}
	rows, err := s.QueryContext(ctx, "SELECT "+examFields+fromExam+where+" ORDER BY e.starts_at,e.id LIMIT ? OFFSET ?", append(args, f.Limit, f.Offset)...)
	if err != nil {
		return nil, 0, err
	}
	defer rows.Close()
	var list []Exam
	for rows.Next() {
		e, err := scanExam(rows)
		if err != nil {
			return nil, 0, err
		}
		list = append(list, e)
	}
	return list, count, rows.Err()
}
func (s *Store) OwnExam(ctx context.Context, teacher int64, id string) (Exam, error) {
	return scanExam(s.QueryRowContext(ctx, "SELECT "+examFields+fromExam+"WHERE "+teacherExamAccess+" AND e.id=?", teacher, id))
}
func (s *Store) Regions(ctx context.Context, student int64) (map[string][]string, error) {
	rows, err := s.QueryContext(ctx, "SELECT DISTINCT e.region,e.venue FROM exams e WHERE "+studentExamAccess+" ORDER BY e.region,e.venue", student, student)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	data := map[string][]string{}
	for rows.Next() {
		var r, v string
		if err = rows.Scan(&r, &v); err != nil {
			return nil, err
		}
		data[r] = append(data[r], v)
	}
	return data, rows.Err()
}

// The sample registration identifies databases seeded before the explicit marker.
const demoSeededSQL = `SELECT EXISTS(SELECT 1 FROM settings WHERE key='demo_seeded')
	OR EXISTS(SELECT 1 FROM registrations WHERE id='BM-DEMO')`

func (s *Store) DemoSeeded(ctx context.Context) (bool, error) {
	var seeded bool
	err := s.QueryRowContext(ctx, demoSeededSQL).Scan(&seeded)
	return seeded, err
}

func (s *Store) SeedDemo(ctx context.Context, studentHash, adminHash string, now time.Time) error {
	return s.Transaction(ctx, func(tx *sql.Tx) error {
		var mode string
		if err := tx.QueryRowContext(ctx, "SELECT value FROM settings WHERE key='payment_mode'").Scan(&mode); err != nil {
			return err
		}
		if mode != "mock" {
			return errors.New("演示账号只适用于模拟数据库")
		}
		var count int
		if err := tx.QueryRowContext(ctx, "SELECT COUNT(*) FROM users").Scan(&count); err != nil {
			return err
		}
		if count != 0 {
			var seeded bool
			if err := tx.QueryRowContext(ctx, demoSeededSQL).Scan(&seeded); err != nil {
				return err
			}
			if !seeded {
				return errors.New("演示初始化需要空数据库或已初始化的演示数据库")
			}
		}
		if _, err := tx.ExecContext(ctx, "INSERT INTO settings VALUES('demo_seeded','1') ON CONFLICT DO NOTHING"); err != nil {
			return err
		}
		if count != 0 {
			// Keep the seeded teacher's ID so older demo classes, exams and sessions still work.
			_, err := tx.ExecContext(ctx, `UPDATE users SET username='admin',password_hash=?
				WHERE username='teacher' AND email='teacher@example.invalid' AND role='teacher'
				AND EXISTS (SELECT 1 FROM registrations WHERE id='BM-DEMO')
				AND NOT EXISTS (SELECT 1 FROM users WHERE username='admin')`, adminHash)
			if err != nil {
				return err
			}
			return seedAuthorizedDemo(ctx, tx, now, false)
		}
		for _, u := range []User{{Username: "admin", Name: "周老师", Email: "teacher@example.invalid", Role: "teacher", Password: adminHash}, {Username: "student", Name: "林予安", Email: "student@example.invalid", Role: "student", StudentNo: "24010101", Password: studentHash}, {Username: "student2", Name: "周妍", Email: "student2@example.invalid", Role: "student", StudentNo: "24010102", Password: studentHash}} {
			if _, err := tx.ExecContext(ctx, "INSERT INTO users(username,name,email,student_no,role,password_hash) VALUES(?,?,?,NULLIF(?,''),?,?)", u.Username, u.Name, u.Email, u.StudentNo, u.Role, u.Password); err != nil {
				return err
			}
		}
		var teacher int64
		if err := tx.QueryRowContext(ctx, "SELECT id FROM users WHERE username='admin'").Scan(&teacher); err != nil {
			return err
		}
		for i, title := range []string{"大学英语水平测试", "大学英语水平测试", "普通话水平模拟测试", "计算机应用能力测试", "软件设计师模拟考试", "信息检索能力考试", "高等数学应用能力测试", "全国计算机等级模拟考试"} {
			starts := now.Add(time.Duration(i+2) * 24 * time.Hour)
			opens, closes := now.Add(-time.Hour), starts.Add(-time.Hour)
			region := []string{"潍坊市", "济南市", "青岛市"}[i%3]
			if i == 7 {
				starts = now.Add(-48 * time.Hour)
				opens = starts.Add(-10 * 24 * time.Hour)
				closes = starts.Add(-time.Hour)
			}
			if _, err := tx.ExecContext(ctx, "INSERT INTO exams VALUES(?,?,?,?,?,?,?,?,?,?,?,?,?)",
				fmt.Sprintf("EX-%04d", 2601+i), teacher, title, region, region[:len(region)-len("市")]+"考点", "考务中心",
				starts.Unix(), starts.Add(2*time.Hour).Unix(), opens.Unix(), closes.Unix(), 20, 3000, nil); err != nil {
				return err
			}
		}
		c, err := tx.ExecContext(ctx, "INSERT INTO classes(teacher_id,name) VALUES(?,?)", teacher, "计科 2401 班")
		if err != nil {
			return err
		}
		id, err := c.LastInsertId()
		if err != nil {
			return err
		}
		for _, m := range []Member{{"24010101", "林予安"}, {"24010102", "周妍"}, {"24010103", "顾悦"}} {
			if _, err = tx.ExecContext(ctx, "INSERT INTO class_members VALUES(?,?,?)", id, m.Number, m.Name); err != nil {
				return err
			}
		}
		var student int64
		if err = tx.QueryRowContext(ctx, "SELECT id FROM users WHERE username='student'").Scan(&student); err != nil {
			return err
		}
		if _, err = tx.ExecContext(ctx, "INSERT INTO registrations VALUES(?,?,?,?,?)", "BM-DEMO", student, "EX-2608", "confirmed", now.Add(-72*time.Hour).Unix()); err != nil {
			return err
		}
		if _, err = tx.ExecContext(ctx, "INSERT INTO orders(id,registration_id,provider,fee_cents,state,created_at,expires_at,paid_at,external_id) VALUES(?,?,?,?,?,?,?,?,?)", "MOCK-DEMO", "BM-DEMO", "mock", 3000, "paid", now.Add(-72*time.Hour).Unix(), now.Add(-71*time.Hour).Unix(), now.Add(-72*time.Hour).Unix(), "MOCK-DEMO-PAID"); err != nil {
			return err
		}
		if _, err = tx.ExecContext(ctx, "INSERT INTO grades VALUES(?,?,?)", "BM-DEMO", 92, now.Unix()); err != nil {
			return err
		}
		if _, err = tx.ExecContext(ctx, "UPDATE exams SET published_at=? WHERE id='EX-2608'", now.Unix()); err != nil {
			return err
		}
		return seedAuthorizedDemo(ctx, tx, now, true)
	})
}
