CREATE TABLE IF NOT EXISTS settings (key TEXT PRIMARY KEY, value TEXT NOT NULL);
CREATE TABLE IF NOT EXISTS users (
 id INTEGER PRIMARY KEY, username TEXT NOT NULL COLLATE NOCASE UNIQUE, name TEXT NOT NULL,
 email TEXT NOT NULL COLLATE NOCASE UNIQUE, student_no TEXT UNIQUE,
 password_hash TEXT NOT NULL, role TEXT NOT NULL CHECK(role IN ('student','teacher')),
 CHECK((role='student' AND student_no IS NOT NULL) OR (role='teacher' AND student_no IS NULL))
);
CREATE TABLE IF NOT EXISTS sessions (
 token_hash TEXT PRIMARY KEY, user_id INTEGER NOT NULL REFERENCES users(id) ON DELETE CASCADE,
 expires_at INTEGER NOT NULL
);
CREATE INDEX IF NOT EXISTS sessions_expiry ON sessions(expires_at);
CREATE TABLE IF NOT EXISTS reset_tokens (
 token_hash TEXT PRIMARY KEY, user_id INTEGER NOT NULL REFERENCES users(id) ON DELETE CASCADE,
 expires_at INTEGER NOT NULL
);
CREATE INDEX IF NOT EXISTS reset_expiry ON reset_tokens(expires_at);
CREATE INDEX IF NOT EXISTS reset_user ON reset_tokens(user_id,expires_at);
CREATE TABLE IF NOT EXISTS registration_codes (
 email TEXT PRIMARY KEY COLLATE NOCASE, code_hash TEXT NOT NULL,
 issued_at INTEGER NOT NULL, expires_at INTEGER NOT NULL, attempts INTEGER NOT NULL DEFAULT 0
);
CREATE INDEX IF NOT EXISTS registration_code_expiry ON registration_codes(expires_at);
CREATE TABLE IF NOT EXISTS exams (
 id TEXT PRIMARY KEY, teacher_id INTEGER NOT NULL REFERENCES users(id), title TEXT NOT NULL,
 region TEXT NOT NULL, venue TEXT NOT NULL, room TEXT NOT NULL, starts_at INTEGER NOT NULL,
 ends_at INTEGER NOT NULL, opens_at INTEGER NOT NULL, closes_at INTEGER NOT NULL,
 capacity INTEGER NOT NULL CHECK(capacity>0), fee_cents INTEGER NOT NULL CHECK(fee_cents BETWEEN 1 AND 100000),
 published_at INTEGER,
 CHECK(opens_at < closes_at AND closes_at <= starts_at AND starts_at < ends_at)
);
CREATE INDEX IF NOT EXISTS exams_schedule ON exams(starts_at,id);
CREATE INDEX IF NOT EXISTS exams_region ON exams(region,venue,starts_at,id);
CREATE INDEX IF NOT EXISTS exams_owner ON exams(teacher_id,starts_at,id);
CREATE TABLE IF NOT EXISTS registrations (
 id TEXT PRIMARY KEY, student_id INTEGER NOT NULL REFERENCES users(id), exam_id TEXT NOT NULL REFERENCES exams(id),
 state TEXT NOT NULL CHECK(state IN ('pending','confirmed','expired')), created_at INTEGER NOT NULL,
 UNIQUE(student_id,exam_id)
);
CREATE INDEX IF NOT EXISTS registration_exam_state ON registrations(exam_id,state);
CREATE TABLE IF NOT EXISTS orders (
 id TEXT PRIMARY KEY, registration_id TEXT NOT NULL REFERENCES registrations(id),
 provider TEXT NOT NULL CHECK(provider IN ('mock','wechat')),
 fee_cents INTEGER NOT NULL CHECK(fee_cents>0),
 state TEXT NOT NULL CHECK(state IN ('pending','paid','closed')),
 created_at INTEGER NOT NULL, expires_at INTEGER NOT NULL, paid_at INTEGER,
 external_id TEXT UNIQUE, code_url TEXT, gateway_started INTEGER NOT NULL DEFAULT 0 CHECK(gateway_started IN (0,1)),
 CHECK((state='paid' AND paid_at IS NOT NULL AND external_id IS NOT NULL) OR
       (state<>'paid' AND paid_at IS NULL AND external_id IS NULL))
);
CREATE UNIQUE INDEX IF NOT EXISTS current_order ON orders(registration_id) WHERE state IN ('pending','paid');
CREATE INDEX IF NOT EXISTS order_history ON orders(registration_id,created_at);
CREATE INDEX IF NOT EXISTS order_expiry ON orders(state,expires_at);
CREATE TABLE IF NOT EXISTS payment_checks (
 order_id TEXT PRIMARY KEY REFERENCES orders(id) ON DELETE CASCADE,
 due_at INTEGER NOT NULL, failed_attempts INTEGER NOT NULL DEFAULT 0,
 last_outcome TEXT NOT NULL DEFAULT 'queued'
);
CREATE INDEX IF NOT EXISTS payment_checks_due ON payment_checks(due_at,order_id);
CREATE TABLE IF NOT EXISTS grades (
 registration_id TEXT PRIMARY KEY REFERENCES registrations(id), score INTEGER NOT NULL CHECK(score BETWEEN 0 AND 100),
 updated_at INTEGER NOT NULL
);
CREATE TABLE IF NOT EXISTS grade_activity (
 id INTEGER PRIMARY KEY, exam_id TEXT NOT NULL REFERENCES exams(id),
 teacher_id INTEGER NOT NULL REFERENCES users(id), registration_id TEXT REFERENCES registrations(id),
 action TEXT NOT NULL CHECK(action IN ('grade_saved','grades_published')), occurred_at INTEGER NOT NULL,
 CHECK((action='grade_saved' AND registration_id IS NOT NULL) OR
       (action='grades_published' AND registration_id IS NULL))
);
CREATE INDEX IF NOT EXISTS grade_activity_exam ON grade_activity(exam_id,id DESC);
CREATE INDEX IF NOT EXISTS grade_activity_registration ON grade_activity(registration_id,id DESC);
CREATE TABLE IF NOT EXISTS classes (
 id INTEGER PRIMARY KEY, teacher_id INTEGER NOT NULL REFERENCES users(id), name TEXT NOT NULL,
 UNIQUE(teacher_id,name)
);
CREATE TABLE IF NOT EXISTS class_members (
 class_id INTEGER NOT NULL REFERENCES classes(id) ON DELETE CASCADE, student_no TEXT NOT NULL, name TEXT NOT NULL,
 PRIMARY KEY(class_id,student_no)
);
CREATE INDEX IF NOT EXISTS class_member_student ON class_members(student_no);
CREATE TABLE IF NOT EXISTS exam_class_scope (
 exam_id TEXT PRIMARY KEY REFERENCES exams(id) ON DELETE CASCADE,
 class_id INTEGER NOT NULL REFERENCES classes(id)
);
CREATE VIEW IF NOT EXISTS exam_statistics AS
 SELECT e.id AS exam_id,e.teacher_id,
        COUNT(CASE WHEN r.state IN ('pending','confirmed') THEN 1 END) AS registered,
        COUNT(CASE WHEN r.state='confirmed' THEN 1 END) AS confirmed,
        COALESCE(SUM(CASE WHEN o.state='paid' THEN o.fee_cents ELSE 0 END),0) AS paid_cents
 FROM exams e LEFT JOIN registrations r ON r.exam_id=e.id
 LEFT JOIN orders o ON o.registration_id=r.id AND o.state='paid'
 GROUP BY e.id,e.teacher_id;

CREATE TABLE IF NOT EXISTS verified_classes (
 class_id INTEGER PRIMARY KEY REFERENCES classes(id) ON DELETE CASCADE
);
CREATE TABLE IF NOT EXISTS campus_exam_organizers (
 teacher_id INTEGER PRIMARY KEY REFERENCES users(id)
);
CREATE TABLE IF NOT EXISTS authority_activity (
 id INTEGER PRIMARY KEY, action TEXT NOT NULL, subject TEXT NOT NULL,
 previous_teacher INTEGER REFERENCES users(id), teacher INTEGER REFERENCES users(id),
 reference TEXT NOT NULL, occurred_at INTEGER NOT NULL
);
CREATE TABLE IF NOT EXISTS authorized_exams (
 exam_id TEXT PRIMARY KEY REFERENCES exams(id) ON DELETE CASCADE
);

-- 每次任职使用独立编号；旧授权不会在再次任职时复活。
CREATE TABLE IF NOT EXISTS teaching_terms (
 id INTEGER PRIMARY KEY, teacher_id INTEGER NOT NULL REFERENCES users(id),
 class_id INTEGER REFERENCES classes(id), duty TEXT NOT NULL CHECK(duty IN ('lead','campus')),
 starts_at INTEGER NOT NULL, ends_at INTEGER, revoked_at INTEGER,
 CHECK((duty='lead' AND class_id IS NOT NULL) OR (duty='campus' AND class_id IS NULL))
);
CREATE INDEX IF NOT EXISTS teaching_terms_teacher ON teaching_terms(teacher_id,class_id,duty);
CREATE UNIQUE INDEX IF NOT EXISTS teaching_terms_current_class ON teaching_terms(class_id) WHERE duty='lead' AND revoked_at IS NULL AND ends_at IS NULL;
CREATE UNIQUE INDEX IF NOT EXISTS teaching_terms_current_campus ON teaching_terms(teacher_id) WHERE duty='campus' AND revoked_at IS NULL AND ends_at IS NULL;
CREATE TABLE IF NOT EXISTS exam_grants (
 exam_id TEXT NOT NULL REFERENCES exams(id) ON DELETE CASCADE,
 term_id INTEGER NOT NULL REFERENCES teaching_terms(id), action TEXT NOT NULL,
 starts_at INTEGER NOT NULL, ends_at INTEGER, revoked_at INTEGER,
 PRIMARY KEY(exam_id,term_id,action)
);
CREATE INDEX IF NOT EXISTS exam_grants_lookup ON exam_grants(exam_id,action,term_id);
CREATE TABLE IF NOT EXISTS payment_discrepancies (
 id INTEGER PRIMARY KEY, order_id TEXT NOT NULL, source TEXT NOT NULL,
 reason TEXT NOT NULL, first_seen INTEGER NOT NULL, last_seen INTEGER NOT NULL,
 occurrences INTEGER NOT NULL DEFAULT 1,
 UNIQUE(order_id,source,reason)
);

CREATE TABLE IF NOT EXISTS login_attempts (
 account_hash TEXT PRIMARY KEY, failures INTEGER NOT NULL DEFAULT 0,
 last_failure INTEGER NOT NULL DEFAULT 0, cooldown_until INTEGER NOT NULL DEFAULT 0,
 lease_token TEXT NOT NULL DEFAULT '', lease_until INTEGER NOT NULL DEFAULT 0
);

CREATE TABLE IF NOT EXISTS teacher_totp (user_id INTEGER PRIMARY KEY REFERENCES users(id) ON DELETE CASCADE, secret BLOB NOT NULL, last_step INTEGER NOT NULL DEFAULT -1);
CREATE TABLE IF NOT EXISTS teacher_challenges (token_hash TEXT PRIMARY KEY, user_id INTEGER NOT NULL REFERENCES users(id) ON DELETE CASCADE, password_hash TEXT NOT NULL, expires_at INTEGER NOT NULL, attempts INTEGER NOT NULL DEFAULT 0, return_to TEXT NOT NULL DEFAULT '');
-- Missing rows on older databases deliberately mean the time is unknown.
CREATE TABLE IF NOT EXISTS payment_activity (
 order_id TEXT PRIMARY KEY REFERENCES orders(id) ON DELETE CASCADE,
 last_checked_at INTEGER, closed_at INTEGER
);
CREATE TRIGGER IF NOT EXISTS order_closed_activity AFTER UPDATE OF state ON orders
WHEN OLD.state='pending' AND NEW.state='closed'
BEGIN
 INSERT INTO payment_activity(order_id,closed_at) VALUES(NEW.id,unixepoch())
 ON CONFLICT(order_id) DO UPDATE SET closed_at=excluded.closed_at;
END;

-- Local simulator only. A gateway charge and its retry job commit together.
CREATE TABLE IF NOT EXISTS mock_charges (
 order_id TEXT PRIMARY KEY REFERENCES orders(id),
 transaction_id TEXT NOT NULL UNIQUE, amount INTEGER NOT NULL CHECK(amount>0),
 paid_at INTEGER NOT NULL
);
CREATE TABLE IF NOT EXISTS mock_intents (
 digest TEXT PRIMARY KEY, expires_at INTEGER NOT NULL
);
CREATE INDEX IF NOT EXISTS mock_intents_expiry ON mock_intents(expires_at);
CREATE TABLE IF NOT EXISTS contest_cache (
 source TEXT PRIMARY KEY, body TEXT NOT NULL, synced_at INTEGER NOT NULL,
 attempted_at INTEGER NOT NULL, failed INTEGER NOT NULL CHECK(failed IN (0,1))
);
CREATE TABLE IF NOT EXISTS saved_contests (
 student_id INTEGER NOT NULL REFERENCES users(id) ON DELETE CASCADE,
 id TEXT NOT NULL, body TEXT NOT NULL, PRIMARY KEY(student_id,id)
);
CREATE TABLE IF NOT EXISTS contest_interests (
 student_id INTEGER PRIMARY KEY REFERENCES users(id) ON DELETE CASCADE,
 keywords TEXT NOT NULL
);
