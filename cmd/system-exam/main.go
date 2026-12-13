package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"log/slog"
	"net"
	"net/http"
	"net/mail"
	"net/url"
	"os"
	"os/signal"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"time"

	"github.com/Xiean730829/System-Exam/internal/auth"
	"github.com/Xiean730829/System-Exam/internal/contest"
	"github.com/Xiean730829/System-Exam/internal/payment"
	"github.com/Xiean730829/System-Exam/internal/store"
	"github.com/Xiean730829/System-Exam/internal/urlguard"
	"github.com/Xiean730829/System-Exam/internal/web"
)

var usernamePattern = regexp.MustCompile("^[A-Za-z0-9_-]{3,32}$")
var studentPattern = regexp.MustCompile("^[A-Za-z0-9-]{3,24}$")

func env(key, defaultValue string) string {
	if v := os.Getenv(key); v != "" {
		return v
	}
	return defaultValue
}
func main() {
	logger := slog.New(slog.NewTextHandler(os.Stderr, nil))
	if err := run(logger); err != nil {
		logger.Error("程序退出", "error", err)
		os.Exit(1)
	}
}
func run(logger *slog.Logger) error {
	demo := flag.Bool("demo", false, "在模拟数据库中初始化演示账号和场次")
	create := flag.String("create-user", "", "创建内部用户的登录名")
	role := flag.String("role", "student", "创建账号的角色")
	name := flag.String("name", "", "创建账号的姓名")
	email := flag.String("email", "", "创建账号的找回邮箱")
	studentNo := flag.String("student-no", "", "学生学号")
	backupDir := flag.String("backup-dir", "", "将已存在的数据库备份到指定目录")
	checkDB := flag.Bool("check-db", false, "检查 EXAM_DB 的 SQLite 完整性和外键")
	resetUser := flag.String("reset-user", "", "用 EXAM_NEW_PASSWORD 重置已存在的账号密码")
	totpGenerate := flag.Bool("totp-generate", false, "生成教师动态口令绑定密钥")
	totpBind := flag.String("totp-bind", "", "为教师绑定动态口令")
	reviewPayments := flag.Bool("payment-review", false, "列出待人工排查的微信订单")
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	mode := env("EXAM_PAYMENT_MODE", "mock")
	if mode != "mock" && mode != "wechat" {
		return errors.New("EXAM_PAYMENT_MODE 只接受 mock 或 wechat")
	}
	if len(os.Args) > 1 && os.Args[1] == "permissions" {
		return managePermissions(ctx, logger, env("EXAM_DB", "data/"+mode+".db"), mode, os.Args[2:])
	}
	flag.Parse()
	if *demo && mode != "mock" {
		return errors.New("演示初始化只适用于模拟模式")
	}
	var actions int
	for _, selected := range []bool{*demo, *create != "", *backupDir != "", *checkDB, *resetUser != "", *reviewPayments, *totpGenerate, *totpBind != ""} {
		if selected {
			actions++
		}
	}
	if actions > 1 {
		return errors.New("启动参数中的演示、建号与维护操作请分别执行")
	}
	database := env("EXAM_DB", "data/"+mode+".db")
	if *totpGenerate {
		secret, err := auth.NewTOTPSecret()
		if err != nil {
			return err
		}
		fmt.Fprintln(os.Stdout, secret)
		return nil
	}
	if *totpBind != "" {
		return bindTOTP(ctx, database, mode, *totpBind)
	}
	if *backupDir != "" || *checkDB || *resetUser != "" || *reviewPayments {
		return maintain(ctx, logger, database, mode, *backupDir, *checkDB, *resetUser, *reviewPayments)
	}
	address := env("EXAM_ADDR", "127.0.0.1:8080")
	host, _, err := net.SplitHostPort(address)
	if err != nil || net.ParseIP(host) == nil || !net.ParseIP(host).IsLoopback() {
		return errors.New("EXAM_ADDR 必须绑定回环地址，例如 127.0.0.1:8080")
	}
	origin := env("EXAM_ORIGIN", "http://"+address)
	parsed, valid := urlguard.Origin(origin)
	if !valid {
		return errors.New("EXAM_ORIGIN 必须为无路径的站点 Origin")
	}
	if mode == "wechat" && parsed.Scheme != "https" {
		return errors.New("真实支付模式要求 EXAM_ORIGIN 使用 HTTPS")
	}
	trustProxy := os.Getenv("EXAM_TRUST_PROXY") == "1"
	if *demo && (parsed.Scheme != "http" || trustProxy) {
		return errors.New("演示账号仅允许本机直连 HTTP")
	}
	if *create == "" && parsed.Scheme == "https" && !trustProxy {
		return errors.New("HTTPS 服务需要同机反向代理并设置 EXAM_TRUST_PROXY=1")
	}
	if mode == "mock" && parsed.Scheme == "http" && parsed.Host != address {
		return errors.New("模拟 HTTP 的站点 Origin 必须对应本地监听地址")
	}
	db, err := store.Open(ctx, database, mode)
	if err != nil {
		return err
	}
	defer db.DB.Close()
	if *create != "" {
		addr, err := mail.ParseAddress(*email)
		if err != nil || addr.Address != *email || strings.ContainsAny(*email, "\r\n") || !usernamePattern.MatchString(*create) ||
			strings.TrimSpace(*name) == "" || len(*name) > 90 ||
			(*role != "student" && *role != "teacher") || (*role == "student" && !studentPattern.MatchString(*studentNo)) || (*role == "teacher" && *studentNo != "") {
			return errors.New("请填写有效的登录名、姓名、邮箱、角色和对应学号")
		}
		password, err := auth.HashPassword(os.Getenv("EXAM_NEW_PASSWORD"))
		if err != nil {
			return err
		}
		if err = db.CreateUser(ctx, store.User{Username: *create, Name: *name, Email: *email, StudentNo: *studentNo, Role: *role, Password: password}); err != nil {
			return err
		}
		logger.Info("已创建内部账号", "role", *role)
		return nil
	}
	if !*demo {
		seeded, err := db.DemoSeeded(ctx)
		if err != nil {
			return err
		}
		if seeded {
			return errors.New("检测到演示数据库，请使用 -demo 本机运行或为正式环境指定独立的 EXAM_DB")
		}
	}
	if *demo {
		hash, err := auth.HashPassword("Classroom-demo-2026!")
		if err != nil {
			return err
		}
		adminHash, err := auth.HashDemoAdminPassword()
		if err != nil {
			return err
		}
		if err = db.SeedDemo(ctx, hash, adminHash, time.Now()); err != nil {
			return err
		}
	}
	p := &payment.Service{Store: db, Mode: mode, MaxCents: 100000}
	if *demo {
		if err = p.StartDemo(); err != nil {
			return fmt.Errorf("无法启动本机模拟支付网关: %w", err)
		}
		defer p.StopDemo()
	}
	var notifyHost string
	if mode == "wechat" {
		p.MaxCents, err = strconv.Atoi(env("EXAM_REAL_MAX_CENTS", "100"))
		if err != nil || p.MaxCents < 1 || p.MaxCents > 100000 {
			return errors.New("EXAM_REAL_MAX_CENTS 必须在 1–100000 分之间")
		}
		notifyURL := env("WECHAT_NOTIFY_URL", origin+"/payments/wechat/notify")
		config := payment.WeChatConfig{
			MerchantID: os.Getenv("WECHAT_MCH_ID"), AppID: os.Getenv("WECHAT_APP_ID"), MerchantSerial: os.Getenv("WECHAT_MCH_SERIAL"),
			PrivateKeyPath: os.Getenv("WECHAT_MCH_PRIVATE_KEY_FILE"), PublicKeyID: os.Getenv("WECHAT_PAY_PUBLIC_KEY_ID"),
			PublicKeyPath: os.Getenv("WECHAT_PAY_PUBLIC_KEY_FILE"), APIv3Key: os.Getenv("WECHAT_API_V3_KEY"), NotifyURL: notifyURL,
		}
		p.Gateway, err = payment.NewWeChat(ctx, config)
		if err != nil {
			return err
		}
		if err = db.BindWeChat(ctx, config.MerchantID, config.AppID); err != nil {
			return err
		}
		callback, _ := url.Parse(notifyURL)
		notifyHost = callback.Host
	}
	var mailer *web.Mailer
	if smtpAddress := os.Getenv("EXAM_SMTP_ADDR"); smtpAddress != "" {
		mailer, err = web.NewMailer(smtpAddress, os.Getenv("EXAM_SMTP_USER"), os.Getenv("EXAM_SMTP_PASSWORD"), os.Getenv("EXAM_SMTP_FROM"))
		if err != nil {
			return err
		}
	}
	var totpEncryptionKey []byte
	if !*demo || os.Getenv("EXAM_TOTP_KEY_FILE") != "" {
		totpEncryptionKey, err = totpKey()
		if err != nil {
			return err
		}
	}
	if err = revokeLegacyTeacherSessions(ctx, db, *demo); err != nil {
		return err
	}
	syncContests := os.Getenv("EXAM_CONTEST_SYNC") != "0"
	handler, err := web.New(web.Config{SyncContests: syncContests, TOTPKey: totpEncryptionKey, Origin: origin, NotifyHost: notifyHost, Demo: *demo, TrustProxy: trustProxy, Store: db, Payments: p, Mail: mailer, Logger: logger})
	if err != nil {
		return err
	}
	srv := &http.Server{Addr: address, Handler: handler, ReadHeaderTimeout: 5 * time.Second, ReadTimeout: 12 * time.Second, WriteTimeout: 20 * time.Second, IdleTimeout: 40 * time.Second, MaxHeaderBytes: 32 << 10}
	var workers sync.WaitGroup
	workers.Go(func() { p.Run(ctx, logger) })
	if syncContests {
		workers.Go(func() { contest.Run(ctx, db, logger) })
	}
	workers.Go(func() {
		timer := time.NewTicker(time.Hour)
		defer timer.Stop()
		for {
			if err := db.CleanAuth(ctx, time.Now()); err != nil && ctx.Err() == nil {
				logger.Warn("清理过期会话未完成")
			}
			select {
			case <-ctx.Done():
				return
			case <-timer.C:
			}
		}
	})
	stopped := make(chan struct{})
	go func() {
		defer close(stopped)
		<-ctx.Done()
		shutdown, cancel := context.WithTimeout(context.Background(), 12*time.Second)
		defer cancel()
		if err := srv.Shutdown(shutdown); err != nil {
			_ = srv.Close()
		}
	}()
	logger.Info("校园考务已启动", "address", address, "origin", origin, "payment", mode)
	err = srv.ListenAndServe()
	stop()
	<-stopped
	workers.Wait()
	if !errors.Is(err, http.ErrServerClosed) {
		return err
	}
	return nil
}

func revokeLegacyTeacherSessions(ctx context.Context, db *store.Store, demo bool) error {
	if demo {
		return nil
	}
	return db.RevokeUnboundTeacherSessions(ctx)
}
