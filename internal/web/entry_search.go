package web

import (
	"crypto/aes"
	"crypto/cipher"
	"crypto/rand"
	"encoding/base64"
	"encoding/binary"
	"net/http"
	"net/url"
	"strings"
	"time"

	"github.com/Xiean730829/System-Exam/internal/store"
)

// Search handles preserve a filter across paging, exports and grade edits.
// They grant no access. Each request still checks the teacher's current role and exam.
func newSearchCipher() (cipher.AEAD, error) {
	var key [32]byte
	rand.Read(key[:])
	block, err := aes.NewCipher(key[:])
	if err != nil {
		return nil, err
	}
	return cipher.NewGCMWithRandomNonce(block)
}
func (s *Server) searchScope(r *http.Request, path, exam string) []byte {
	return []byte(s.cookies.Read(r, "session") + "\n" + path + "\n" + exam)
}
func (s *Server) sealSearch(r *http.Request, path, exam, text string) string {
	data := binary.BigEndian.AppendUint64(nil, uint64(time.Now().Add(15*time.Minute).Unix()))
	enc := s.searchCipher.Seal(nil, nil, append(data, text...), s.searchScope(r, path, exam))
	return base64.RawURLEncoding.EncodeToString(enc)
}
func (s *Server) openSearch(r *http.Request, exam, handle string) (string, bool) {
	if len(handle) > 200 {
		return "", false
	}
	enc, err := base64.RawURLEncoding.Strict().DecodeString(handle)
	if err != nil {
		return "", false
	}
	data, err := s.searchCipher.Open(nil, nil, enc, s.searchScope(r, r.URL.Path, exam))
	if err != nil || len(data) <= 8 || binary.BigEndian.Uint64(data) <= uint64(time.Now().Unix()) {
		return "", false
	}
	return string(data[8:]), true
}
func (s *Server) searchEntries(w http.ResponseWriter, r *http.Request, u store.User) {
	path := strings.TrimSuffix(r.URL.Path, "/search")
	exam := r.PostForm.Get("exam")
	text := strings.TrimSpace(r.PostForm.Get("q"))
	if len(text) > 100 || len(r.PostForm["q"]) != 1 {
		s.fail(w, r, u, 400, "搜索条件过长或重复，请重新填写。")
		return
	}
	if _, err := s.config.Store.OwnExam(r.Context(), u.ID, exam); err != nil {
		s.dbError(w, r, u, err)
		return
	}
	q := url.Values{"exam": {exam}}
	if state := r.PostForm.Get("state"); state == "confirmed" || state == "pending" || state == "expired" {
		q.Set("state", state)
	}
	if text != "" {
		q.Set("filter", s.sealSearch(r, path, exam, text))
	}
	http.Redirect(w, r, path+"?"+q.Encode(), http.StatusSeeOther)
}
