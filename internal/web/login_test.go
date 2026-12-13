package web

import "testing"

func TestLoginReturnIsRoleLocal(t *testing.T) {
	for _, tc := range []struct{ role, input, want string }{
		{"student", "/student/exams?region=Jinan&fragment=1", "/student/exams?region=Jinan"},
		{"teacher", "/teacher/statistics?exam=EX-1&export=csv", "/teacher/statistics?exam=EX-1"},
		{"student", "/student/pay/EXAM01", "/student/pay/EXAM01"},
		{"student", "/student/pay/EXAM01/status", ""},
		{"student", "//elsewhere.example/student/exams", ""},
		{"student", "https://elsewhere.example/", ""},
		{"teacher", "/teacher/login", ""},
		{"teacher", "/student/exams", ""},
		{"teacher", "/teacher/../login", ""},
		{"student", "/student/%2e%2e/anything", ""},
	} {
		if got := loginReturn(tc.role, tc.input); got != tc.want {
			t.Errorf("loginReturn(%q, %q) = %q, want %q", tc.role, tc.input, got, tc.want)
		}
	}
}
