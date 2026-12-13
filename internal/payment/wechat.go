package payment

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"regexp"
	"strings"
	"time"

	"github.com/Xiean730829/System-Exam/internal/store"
	"github.com/Xiean730829/System-Exam/internal/urlguard"
	"github.com/wechatpay-apiv3/wechatpay-go/core"
	"github.com/wechatpay-apiv3/wechatpay-go/core/auth/verifiers"
	"github.com/wechatpay-apiv3/wechatpay-go/core/notify"
	"github.com/wechatpay-apiv3/wechatpay-go/core/option"
	"github.com/wechatpay-apiv3/wechatpay-go/services/payments"
	"github.com/wechatpay-apiv3/wechatpay-go/services/payments/native"
	"github.com/wechatpay-apiv3/wechatpay-go/utils"
)

var (
	ErrOrderMissing   = errors.New("微信侧查无此订单")
	ErrAlreadyPaid    = errors.New("微信侧订单已支付")
	ErrNotification   = errors.New("微信支付通知验证失败")
	merchantID        = regexp.MustCompile("^[0-9]{8,20}$")
	appID             = regexp.MustCompile("^wx[0-9a-fA-F]{16}$")
	publicKeyID       = regexp.MustCompile("^PUB_KEY_ID_[0-9A-Za-z]+$")
	certificateSerial = regexp.MustCompile("^[0-9A-Fa-f]{16,64}$")
	nativeCodeQuery   = regexp.MustCompile(`^pr=[a-zA-Z0-9._~-]+$`)
	orderID           = regexp.MustCompile("^EXAM[0-9A-F]{24}$")
)

type WeChatConfig struct{ MerchantID, AppID, MerchantSerial, PrivateKeyPath, PublicKeyID, PublicKeyPath, APIv3Key, NotifyURL string }
type WeChat struct {
	api    native.NativeApiService
	notify *notify.Handler
	config WeChatConfig
}

func NewWeChat(ctx context.Context, c WeChatConfig) (*WeChat, error) {
	if !merchantID.MatchString(c.MerchantID) || !appID.MatchString(c.AppID) || !certificateSerial.MatchString(c.MerchantSerial) ||
		!publicKeyID.MatchString(c.PublicKeyID) || len(c.APIv3Key) != 32 {
		return nil, errors.New("请检查商户号、AppID、证书序列号、微信支付公钥 ID 与 32 字节 APIv3 密钥")
	}
	if !validNotifyURL(c.NotifyURL) {
		return nil, errors.New("回调须为 HTTPS 域名下的 /payments/wechat/notify")
	}
	privateKey, err := utils.LoadPrivateKeyWithPath(c.PrivateKeyPath)
	if err != nil {
		return nil, errors.New("无法读取商户私钥")
	}
	publicKey, err := utils.LoadPublicKeyWithPath(c.PublicKeyPath)
	if err != nil {
		return nil, errors.New("无法读取微信支付公钥")
	}
	if privateKey.N.BitLen() < 2048 || publicKey.N.BitLen() < 2048 {
		return nil, errors.New("微信支付密钥至少为 RSA 2048 位")
	}
	client, err := core.NewClient(ctx, option.WithWechatPayPublicKeyAuthCipher(c.MerchantID, c.MerchantSerial, privateKey, c.PublicKeyID, publicKey),
		option.WithHTTPClient(&http.Client{Timeout: 8 * time.Second, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}))
	if err != nil {
		return nil, errors.New("微信支付客户端初始化失败")
	}
	handler, err := notify.NewRSANotifyHandler(c.APIv3Key, verifiers.NewSHA256WithRSAPubkeyVerifier(c.PublicKeyID, *publicKey))
	if err != nil {
		return nil, err
	}
	return &WeChat{native.NativeApiService{Client: client}, handler, c}, nil
}

func validNotifyURL(raw string) bool {
	u, err := url.Parse(raw)
	return err == nil && u.Scheme == "https" && urlguard.Authority(u) && u.RawQuery == "" && !u.ForceQuery && !strings.Contains(raw, "#") && u.EscapedPath() == "/payments/wechat/notify"
}

// ValidCodeURL is checked both at prepay and before rendering a stored code.
func ValidCodeURL(raw string) bool {
	u, err := url.Parse(raw)
	return err == nil && len(raw) <= 512 && u.Scheme == "weixin" && u.Host == "wxpay" && u.User == nil && u.Opaque == "" && u.EscapedPath() == "/bizpayurl" && !strings.Contains(raw, "#") && nativeCodeQuery.MatchString(u.RawQuery)
}

func (w *WeChat) Prepay(ctx context.Context, o store.Order) (string, error) {
	expires := time.Unix(o.Expires, 0).UTC()
	description := "校园考务-" + o.ExamID
	reply, _, err := w.api.Prepay(ctx, native.PrepayRequest{Appid: &w.config.AppID, Mchid: &w.config.MerchantID, Description: &description,
		OutTradeNo: &o.ID, TimeExpire: &expires, NotifyUrl: &w.config.NotifyURL,
		Amount: &native.Amount{Total: core.Int64(int64(o.Fee)), Currency: core.String("CNY")}})
	if err != nil {
		return "", gatewayError(err)
	}
	code := value(reply.CodeUrl)
	if !ValidCodeURL(code) {
		return "", ErrUnavailable
	}
	return code, nil
}

func (w *WeChat) Query(ctx context.Context, id string) (string, store.Receipt, error) {
	tx, _, err := w.api.QueryOrderByOutTradeNo(ctx, native.QueryOrderByOutTradeNoRequest{OutTradeNo: &id, Mchid: &w.config.MerchantID})
	if err != nil {
		return "", store.Receipt{}, gatewayError(err)
	}
	if tx == nil || value(tx.OutTradeNo) != id || !w.belongs(*tx) {
		return "", store.Receipt{}, store.ErrPaymentMismatch
	}
	state := value(tx.TradeState)
	if state != "SUCCESS" {
		return state, store.Receipt{}, nil
	}
	receipt, err := w.receipt(*tx)
	return state, receipt, err
}
func (w *WeChat) Close(ctx context.Context, id string) error {
	_, err := w.api.CloseOrder(ctx, native.CloseOrderRequest{OutTradeNo: &id, Mchid: &w.config.MerchantID})
	return gatewayError(err)
}

func (w *WeChat) Verify(ctx context.Context, r *http.Request) (store.Receipt, error) {
	for _, name := range []string{"Wechatpay-Timestamp", "Wechatpay-Nonce", "Wechatpay-Serial", "Wechatpay-Signature"} {
		if values := r.Header.Values(name); len(values) != 1 || values[0] == "" {
			return store.Receipt{}, ErrNotification
		}
	}
	body, err := io.ReadAll(r.Body)
	if err != nil {
		return store.Receipt{}, ErrNotification
	}
	var envelope notify.Request
	if err = json.Unmarshal(body, &envelope); err != nil || envelope.Resource == nil || len(envelope.Resource.Nonce) != 12 ||
		envelope.EventType != "TRANSACTION.SUCCESS" || envelope.ResourceType != "encrypt-resource" || envelope.ID == "" {
		return store.Receipt{}, ErrNotification
	}
	r.Body = io.NopCloser(bytes.NewReader(body))
	var tx payments.Transaction
	if _, err = w.notify.ParseNotifyRequest(ctx, r, &tx); err != nil {
		return store.Receipt{}, ErrNotification
	}
	return w.receipt(tx)
}
func (w *WeChat) belongs(tx payments.Transaction) bool {
	return value(tx.Appid) == w.config.AppID && value(tx.Mchid) == w.config.MerchantID
}
func (w *WeChat) receipt(tx payments.Transaction) (store.Receipt, error) {
	order := value(tx.OutTradeNo)
	if !w.belongs(tx) || value(tx.TradeType) != "NATIVE" || value(tx.TradeState) != "SUCCESS" || !orderID.MatchString(order) || value(tx.TransactionId) == "" ||
		tx.Amount == nil || tx.Amount.Total == nil || *tx.Amount.Total < 1 || *tx.Amount.Total > 100000 || value(tx.Amount.Currency) != "CNY" {
		return store.Receipt{}, store.ErrPaymentMismatch
	}
	paid, err := time.Parse(time.RFC3339, value(tx.SuccessTime))
	if err != nil {
		return store.Receipt{}, store.ErrPaymentMismatch
	}
	return store.Receipt{OrderID: order, Provider: "wechat", TransactionID: value(tx.TransactionId), Currency: "CNY", Amount: int(*tx.Amount.Total), PaidAt: paid.Unix()}, nil
}
func value(v *string) string {
	if v == nil {
		return ""
	}
	return *v
}
func gatewayError(err error) error {
	if err == nil {
		return nil
	}
	var api *core.APIError
	if errors.As(err, &api) {
		switch api.Code {
		case "ORDER_NOT_EXIST":
			if api.StatusCode == http.StatusNotFound {
				return ErrOrderMissing
			}
		case "ORDERPAID":
			return ErrAlreadyPaid
		}
		return fmt.Errorf("微信支付接口未完成（HTTP %d）", api.StatusCode)
	}
	return ErrUnavailable
}
