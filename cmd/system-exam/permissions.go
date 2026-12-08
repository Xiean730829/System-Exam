package main

import (
	"bytes"
	"context"
	"encoding/csv"
	"errors"
	"flag"
	"fmt"
	"io"
	"log/slog"
	"os"
	"regexp"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/Xiean730829/System-Exam/internal/store"
)

var referencePattern = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._/-]{0,79}$`)

func managePermissions(ctx context.Context, logger *slog.Logger, path, mode string, args []string) error {
	if len(args) == 0 {
		return errors.New("权限命令：list、assign-class、revoke-class、grant-campus、revoke-campus、handoff-exam")
	}
	flags := flag.NewFlagSet("permissions "+args[0], flag.ContinueOnError)
	var teacher, name, rosterPath, exam, reference string
	var class int64
	switch args[0] {
	case "assign-class":
		flags.StringVar(&teacher, "teacher", "", "教师登录名")
		flags.Int64Var(&class, "class-id", 0, "已有班级编号，省略则新建")
		flags.StringVar(&name, "name", "", "班级名称")
		flags.StringVar(&rosterPath, "roster", "", "经教务核验的 UTF-8 CSV 名单路径")
	case "revoke-class":
		flags.Int64Var(&class, "class-id", 0, "班级编号")
	case "grant-campus", "revoke-campus":
		flags.StringVar(&teacher, "teacher", "", "教师登录名")
	case "handoff-exam":
		flags.StringVar(&exam, "exam", "", "场次编号")
		flags.StringVar(&teacher, "teacher", "", "接手教师登录名")
	case "list":
	default:
		return errors.New("未知权限命令")
	}
	if args[0] != "list" {
		flags.StringVar(&reference, "ref", "", "教务工单或审批记录编号")
	}
	if err := flags.Parse(args[1:]); err != nil {
		return err
	}
	if flags.NArg() != 0 || (args[0] != "list" && !referencePattern.MatchString(reference)) {
		return errors.New("请填写有效的 -ref 审批编号，并检查多余参数")
	}
	db, err := store.OpenExisting(ctx, path, mode)
	if err != nil {
		return err
	}
	defer db.DB.Close()
	now := time.Now()
	switch args[0] {
	case "assign-class":
		name = strings.TrimSpace(name)
		if !usernamePattern.MatchString(teacher) || class < 0 || (class == 0 && name == "") || utf8.RuneCountInString(name) > 30 || rosterPath == "" {
			return errors.New("请填写教师登录名和名单路径。新班级需要名称，已有班级需要班级编号")
		}
		f, err := os.Open(rosterPath)
		if err != nil {
			return err
		}
		defer f.Close()
		roster, err := readOfficialRoster(f)
		if err != nil {
			return err
		}
		id, err := db.AssignClass(ctx, class, teacher, name, roster, reference, now)
		if err != nil {
			return err
		}
		logger.Info("班级已核验分配", "class_id", id, "members", len(roster))
		return nil
	case "revoke-class":
		if class <= 0 {
			return errors.New("请填写有效班级编号")
		}
		return db.RevokeClass(ctx, class, reference, now)
	case "grant-campus", "revoke-campus":
		if !usernamePattern.MatchString(teacher) {
			return errors.New("请填写有效教师登录名")
		}
		return db.SetCampusExamAuthority(ctx, teacher, reference, args[0] == "grant-campus", now)
	case "handoff-exam":
		if exam == "" || len(exam) > 40 || !usernamePattern.MatchString(teacher) {
			return errors.New("请填写场次编号和有效教师登录名")
		}
		return db.HandoffExam(ctx, exam, teacher, reference, now)
	default:
		return logPermissionSummary(ctx, logger, db)
	}
}

func logPermissionSummary(ctx context.Context, logger *slog.Logger, db *store.Store) error {
	rows, err := db.QueryContext(ctx, `SELECT c.id,c.name,u.username,v.class_id IS NOT NULL
		FROM classes c JOIN users u ON u.id=c.teacher_id LEFT JOIN verified_classes v ON v.class_id=c.id ORDER BY c.id`)
	if err != nil {
		return err
	}
	defer rows.Close()
	for rows.Next() {
		var id int64
		var name, teacher string
		var verified bool
		if err = rows.Scan(&id, &name, &teacher, &verified); err != nil {
			return err
		}
		logger.Info("班级权限", "class_id", id, "name", name, "teacher", teacher, "verified", verified)
	}
	if err = rows.Err(); err != nil {
		return err
	}
	if err = rows.Close(); err != nil {
		return err
	}
	exams, err := db.QueryContext(ctx, `SELECT e.id,u.username,COALESCE(sc.class_id,0),a.exam_id IS NOT NULL
		FROM exams e JOIN users u ON u.id=e.teacher_id LEFT JOIN exam_class_scope sc ON sc.exam_id=e.id
		LEFT JOIN authorized_exams a ON a.exam_id=e.id ORDER BY e.id`)
	if err != nil {
		return err
	}
	defer exams.Close()
	for exams.Next() {
		var id, teacher string
		var class int64
		var authorized bool
		if err = exams.Scan(&id, &teacher, &class, &authorized); err != nil {
			return err
		}
		logger.Info("场次权限记录", "exam_id", id, "teacher", teacher, "class_id", class, "reviewed", authorized)
	}
	return exams.Err()
}

func readOfficialRoster(r io.Reader) ([]store.Member, error) {
	const maxBytes = 256 << 10
	data, err := io.ReadAll(io.LimitReader(r, maxBytes+1))
	if err != nil {
		return nil, err
	}
	if len(data) > maxBytes || !utf8.Valid(data) {
		return nil, errors.New("名单须为 256 KiB 以内的 UTF-8 CSV 文件")
	}
	reader := csv.NewReader(bytes.NewReader(bytes.TrimPrefix(data, []byte{0xef, 0xbb, 0xbf})))
	reader.FieldsPerRecord = 2
	header, err := reader.Read()
	if err != nil || header[0] != "学号" || header[1] != "姓名" {
		return nil, errors.New("名单表头应为「学号,姓名」")
	}
	var members []store.Member
	seen := map[string]bool{}
	for {
		fields, err := reader.Read()
		if errors.Is(err, io.EOF) {
			break
		}
		row := len(members) + 2
		if err != nil {
			return nil, fmt.Errorf("名单第 %d 条格式不正确", row)
		}
		number, name := strings.TrimSpace(fields[0]), strings.TrimSpace(fields[1])
		if !studentPattern.MatchString(number) || name == "" || utf8.RuneCountInString(name) > 30 ||
			strings.ContainsAny(name, "\r\n\t\x00") || seen[number] {
			return nil, fmt.Errorf("名单第 %d 条包含无效或重复数据", row)
		}
		seen[number] = true
		members = append(members, store.Member{Number: number, Name: name})
		if len(members) > 1000 {
			return nil, errors.New("一份班级名单最多包含 1000 人")
		}
	}
	if len(members) == 0 {
		return nil, errors.New("名单至少应包含一名学生")
	}
	return members, nil
}
