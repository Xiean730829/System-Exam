package web

import (
	"net/http"

	"github.com/Xiean730829/System-Exam/internal/store"
)

func (s *Server) takeSlot(w http.ResponseWriter, r *http.Request, u store.User, slots chan struct{}, message string) bool {
	select {
	case slots <- struct{}{}:
		return true
	default:
		w.Header().Set("Retry-After", "5")
		s.fail(w, r, u, http.StatusServiceUnavailable, message)
		return false
	}
}
