package web

import "testing"

func TestLoginReturnIsRoleLocal(t *testing.T) {
	for _, tc := range []struct{ role, input, want string }{
		{"student", "/student/exams?region=Jinan&fragment=1", "/student/exams?region=Jinan"},
		{"teacher", "/teacher/statistics?exam=EX-1&export=csv", "/teacher/statistics?exam=EX-1"},
		{"student", "/student/pay/EXAM01?amount=1&result=success", "/student/pay/EXAM01"},
		{"student", "/student/scores?exam=EX-1&no=private&token=secret", "/student/scores?exam=EX-1"},
		{"teacher", "/teacher/grades?exam=EX-1&q=private", "/teacher/grades?exam=EX-1"},
		{"student", "/student/exams?region=a&region=b", "/student/exams"},
		{"student", "/student/pay/EXAM01", "/student/pay/EXAM01"},
		{"student", "/student/pay/EXAM01/status", ""},
		{"student", "//elsewhere.example/student/exams", ""},
		{"student", "https://elsewhere.example/", ""},
		{"teacher", "/teacher/login", ""},
		{"teacher", "/teacher/anything", ""},
		{"student", "/student/pay/x/open", ""},
		{"student", "/student/external/cet/signup", "/student/external/cet/signup"},
		{"student", "/student/registrations/42/ticket", "/student/registrations/42/ticket"},
		{"teacher", "/student/exams", ""},
		{"teacher", "/teacher/../login", ""},
		{"student", "/student/%2e%2e/anything", ""},
	} {
		if got := loginReturn(tc.role, tc.input); got != tc.want {
			t.Errorf("loginReturn(%q, %q) = %q, want %q", tc.role, tc.input, got, tc.want)
		}
	}
}
