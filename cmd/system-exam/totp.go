package main

import (
	"context"
	"encoding/base64"
	"errors"
	"fmt"
	"github.com/Xiean730829/System-Exam/internal/auth"
	"github.com/Xiean730829/System-Exam/internal/store"
	"os"
	"strings"
	"time"
)

func totpKey() ([]byte, error) {
	path := os.Getenv("EXAM_TOTP_KEY_FILE")
	if path == "" {
		return nil, errors.New("须设置 EXAM_TOTP_KEY_FILE")
	}
	b, e := os.ReadFile(path)
	if e != nil {
		return nil, e
	}
	key, e := base64.StdEncoding.DecodeString(strings.TrimSpace(string(b)))
	if e != nil || len(key) != 32 {
		return nil, errors.New("动态口令加密密钥须为 32 字节的 base64")
	}
	return key, nil
}
func bindTOTP(ctx context.Context, database, mode, user string) error {
	key, e := totpKey()
	if e != nil {
		return e
	}
	secret := strings.ToUpper(strings.TrimSpace(os.Getenv("EXAM_TOTP_SECRET")))
	step, ok := auth.TOTP(secret, os.Getenv("EXAM_TOTP_CODE"), time.Now())
	if !ok {
		return errors.New("动态口令无效")
	}
	db, e := store.OpenExisting(ctx, database, mode)
	if e != nil {
		return e
	}
	defer db.DB.Close()
	u, e := db.UserByUsername(ctx, user)
	if e != nil {
		return e
	}
	cipher, e := auth.EncryptTOTP(key, secret)
	if e != nil {
		return e
	}
	if e = db.BindTOTP(ctx, u.ID, cipher, step); e != nil {
		return e
	}
	fmt.Fprintln(os.Stdout, "已绑定动态口令并撤销该账号所有会话。")
	return nil
}
