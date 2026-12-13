package main

import (
	"context"
	"errors"
	"log/slog"
	"os"
	"time"

	"github.com/Xiean730829/System-Exam/internal/auth"
	"github.com/Xiean730829/System-Exam/internal/store"
)

func maintain(ctx context.Context, logger *slog.Logger, path, mode, backupDir string, checkDB bool, resetUser string, reviewPayments bool) error {
	if checkDB {
		if err := store.CheckDatabase(ctx, path); err != nil {
			return err
		}
		logger.Info("数据库完整性和外键检查通过")
		return nil
	}
	db, err := store.OpenExisting(ctx, path, mode)
	if err != nil {
		return err
	}
	defer db.DB.Close()
	if backupDir != "" {
		snapshot, err := db.Backup(ctx, backupDir, time.Now())
		if err != nil {
			return err
		}
		logger.Info("数据库备份完成且检查通过", "file", snapshot)
		return nil
	}
	if reviewPayments {
		list, err := db.PaymentReview(ctx, time.Now())
		if err != nil {
			return err
		}
		for _, check := range list {
			logger.Info("订单待核对", "order", check.OrderID, "outcome", check.LastOutcome,
				"expired_at", time.Unix(check.Expires, 0), "next_check", time.Unix(check.Due, 0))
		}
		logger.Info("待排查订单列表", "shown", len(list))
		return nil
	}

	if !usernamePattern.MatchString(resetUser) {
		return errors.New("请填写有效的登录名")
	}
	user, err := db.UserByUsername(ctx, resetUser)
	if err != nil {
		return err
	}
	hash, err := auth.HashPassword(os.Getenv("EXAM_NEW_PASSWORD"))
	if err != nil {
		return err
	}
	if err = db.ChangePassword(ctx, user.ID, user.Password, hash); err != nil {
		return err
	}
	logger.Info("密码已重置，原登录会话和找回链接已撤销")
	return nil
}
