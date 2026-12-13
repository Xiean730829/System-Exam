# 校园考务系统

计算机网络课程设计。使用 Go、HTML 模板和 SQLite，支持考试报名、缴费、查分、教师场次与班级管理、按场次统计和 CSV 导出。支付模式包括本地模拟与微信 Native 直连商户。

## 在 Windows 上启动演示

解压 Windows 演示包后，双击 `start-demo.cmd`，看到服务启动提示后打开下方登录链接。脚本使用独立的 `data/campus-demo-v2.db`，仅在本机模拟支付，关闭窗口即可停止。源码目录运行同一脚本需要 Go 1.27.4。

也可在源码目录用 PowerShell 启动默认演示库。

~~~powershell
go run ./cmd/system-exam -demo
~~~

学生打开 [学生登录](http://127.0.0.1:8080/login)，用 `student` 或 `student2` / `Classroom-demo-2026!`。教师打开 [教师登录](http://127.0.0.1:8080/teacher/login)，用 `admin` / `admin123`。演示库默认为 `data/mock.db`，仅供本机直连并使用 `-demo` 启动。非演示环境请设置独立的 `EXAM_DB`。

- 学生登录后可以按地区、考点、月份查找场次，确认报名并完成模拟缴费。已有待缴费订单可直接从场次续办。在「我的报名」打开准考凭证，或查询已发布的本人结果。
- 教师可以选择对应场次核验订单，编辑班级、批量录入学生、筛出未报名学生并导出记录。新建场次时可选择全部学生或自己管理的某个班级。演示版附带「班级专场 · 计算机基础」。演示学生可查询已发布的 92 分。教师在「成绩管理」选择「校内英语阶段测试」，核对并重新输入当前密码后，可发布已录入的 88 分。
- 「其他考试」收录 CET、NCRE、普通话、软考和一级建造师的报名入口及官网公告。进入官网前先核对机构、域名和意向考区。地区选择只用于站内提示。
- CET 水印取自教育部教育考试院发布的[报名流程截图](https://resource.neea.edu.cn/project/CET/News/RegisterFlow.pdf?v=261.1)，用于课设中的考试主题识别。其余考试使用随项目提供的学科图标和独立配色。

## 自动发现竞赛

学生端新增[赛事发现](docs/赛事发现.md)。系统后台读取合工大、CCF CCSP、Codeforces 和 AtCoder 的公开信息。可设置关注方向、查看未来七天日程、关注具体赛事和导出日历。初次启动需要等待网络返回。失败时保留已有缓存，蓝桥杯和三创赛的赛道信息另有人工核对记录。仅在校外平台完成外部赛事报名，校内订单不受影响。

## 课堂演示支付安全

在缴费页点「模拟扫码」，展开「演示异常处理」。先试签名错误，再试扣款后通知丢失，最后核对原订单。可按[模拟支付与 URL 验收](docs/模拟支付与URL验收.md)演示重启恢复、重复提交保护与教师搜索隐私。此功能仅在本机 `-demo` 模式开放，不涉及真实资金。未启用演示的 mock 服务会暂停新报名。

## 正式环境升级前

1. 备份数据库，在副本上演练。按[教师动态口令](docs/教师动态口令.md)创建并妥善保管库外密钥，设置 `EXAM_TOTP_KEY_FILE` 后再启动正式服务。未绑定口令的教师必须先由管理员绑定，已有单因素会话会在正式启动时被撤销。
2. 旧的场次标记不会自动转成新任期。按[授权与交接](docs/authorization.md)核验班级或公开考务资格，再逐场交接。原订单仍可核对。名单和成绩的导出需[分别授权](docs/场次职责.md)。
3. [订单核对](docs/订单核对.md)说明付款结果未知时的处理。[开发进度](docs/任期与支付进度.md)列出集成测试范围和未完成功能。

## 微信 Native 真实支付

直连 Native 需要开通对应权限的微信支付商户号，以及与商户绑定的合规 AppID。普通个人收款码无法替代此 API。文档中的小微商户由具备资格的支付服务商进件，适用范围和直连方式不同。本项目使用微信支付官方 Go SDK 对接直连商户。[Native 产品介绍](https://pay.wechatpay.cn/doc/v3/merchant/4012791874) · [小微商户说明](https://pay.wechatpay.cn/doc/v2/partner/4014115330) · [官方 Go SDK](https://github.com/wechatpay-apiv3/wechatpay-go)

真实支付模式使用独立数据库，默认 data/wechat.db。先设置对应环境变量，再创建内部账号并启动。密钥文件放在仓库之外。下面的域名和路径仅为填写示例。

~~~powershell
$env:EXAM_PAYMENT_MODE = "wechat"
$env:EXAM_ORIGIN = "https://exam.example.com"
$env:EXAM_TRUST_PROXY = "1"
$env:WECHAT_NOTIFY_URL = "https://notify.example.com/payments/wechat/notify"
$env:EXAM_REAL_MAX_CENTS = "100"
$env:WECHAT_MCH_ID = "<商户号>"
$env:WECHAT_APP_ID = "<绑定的 AppID>"
$env:WECHAT_MCH_SERIAL = "<商户 API 证书序列号>"
$env:WECHAT_MCH_PRIVATE_KEY_FILE = "C:\private\apiclient_key.pem"
$env:WECHAT_PAY_PUBLIC_KEY_ID = "<微信支付公钥 ID>"
$env:WECHAT_PAY_PUBLIC_KEY_FILE = "C:\private\pub_key.pem"
$env:WECHAT_API_V3_KEY = Read-Host "输入 APIv3 密钥" -MaskInput
~~~

应用固定监听回环地址，默认 127.0.0.1:8080。使用同机 HTTPS 反向代理保留原始 Host，覆盖协议和客户端地址请求头。配置方法见 [网络与登录验收](docs/network.md) · [报名、名单和成绩复核](docs/workflow.md) · [教师和学生之间的授权关系](docs/authorization.md)。微信需要能访问通知域名的 HTTPS 回调路径。单独使用通知域名时，公网代理只需转发精确的 POST /payments/wechat/notify。其余路径由私人站点访问规则保护。回调不依赖浏览器会话，收到报文后会验证微信签名。反向代理避免记录 /reset 的查询参数和回调原文。

微信模式默认单笔上限 100 分。创建一个 0.01 元测试场次后，从学生账号生成付款二维码，核对收款方和金额，再用微信确认付款。成功后在学生订单和教师统计里核对同一笔交易。微信真实支付涉及商户权限、真实密钥和可访问的通知地址。[Native 下单与查单](https://pay.wechatpay.cn/doc/v3/merchant/4012791891) · [支付成功通知](https://pay.wechatpay.cn/doc/v3/merchant/4012791882)

## 学生注册、内部账号与账号找回

登录页提供邮箱验证码注册。用 `-demo` 启动且未配置 SMTP 时，验证码直接显示在注册页面。注册验证码 10 分钟有效，同邮箱 60 秒后可重发，每个验证码最多尝试 5 次。

自助注册创建学生账号并分配考生编号。校内学号、班级任课关系和公开考试权限由考务人员核验。正式教师使用教务分配的名单，演示版可编辑样例班级。校内学号用于匹配官方名单。

~~~powershell
$env:EXAM_DB = "data/internal.db"
$env:EXAM_NEW_PASSWORD = Read-Host "输入至少 12 字节的新密码" -MaskInput
go run ./cmd/system-exam -create-user teacher01 -role teacher -name "周老师" -email "teacher@example.com"
go run ./cmd/system-exam -create-user student01 -role student -name "林同学" -email "student@example.com" -student-no 24010101
Remove-Item Env:EXAM_NEW_PASSWORD
# 完成上方的密钥配置和教师绑定后启动
go run ./cmd/system-exam
~~~

配置 EXAM_SMTP_ADDR、EXAM_SMTP_USER、EXAM_SMTP_PASSWORD 和 EXAM_SMTP_FROM 后，注册验证码和账号找回邮件通过 SMTP TLS 发送。找回邮件包含登录名和 20 分钟有效的一次性重置链接。「账号安全」可验证当前密码后设置新密码，或退出其他会话。学生会话有效期为 12 小时，教师为 2 小时。同一浏览器切换账号会撤销当前会话。修改或找回密码后，新密码写入和旧会话、重置链接撤销在同一事务完成。

## 验证

~~~text
go test ./...
go vet ./...
~~~

[需求、E-R 模型、接口和网络安全设计](docs/design.md) · [账号、缴费与故障恢复](docs/recovery.md) · [网络与登录验收](docs/network.md)
