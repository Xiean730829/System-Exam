# 网上报名及查分设计说明

## 需求与架构

| 功能 | 行为 |
| --- | --- |
| 登录 | 登录、退出、邮箱验证码注册与找回。浏览器保存随机会话令牌，数据库保存令牌哈希和到期时间 |
| 报名 | 按考试名称、编号、地区、考点和月份查找。确认后保留考位，缴费成功确认报名 |
| 教师管理 | 创建本人负责的场次、维护班级名单、筛选报名记录、核对后发布成绩和导出 CSV |
| 数据存储 | SQLite 保存帐号、班级、场次、报名、订单和成绩。统计使用同一订单状态口径 |

一个 Go 进程使用 net/http 处理路由，使用 html/template 渲染学生与教师页面。查询与写入使用参数化 SQL。支付适配器按运行环境切换，模拟与真实使用独立文件。数据库定义见 [schema.sql](../internal/store/schema.sql)。

## E-R 模型

~~~mermaid
erDiagram
    USER ||--o{ EXAM : "管理场次"
    USER ||--o{ REGISTRATION : "提交报名"
    EXAM ||--o{ REGISTRATION : "接收报名"
    REGISTRATION ||--o{ ORDER : "产生订单"
    REGISTRATION ||--o| GRADE : "对应成绩"
    USER ||--o{ CLASS : "管理班级"
    CLASS ||--o{ CLASS_MEMBER : "包含名单成员"
~~~

班级名单可以先于账号创建。校内账号使用唯一学号，班级核验时以学号连接账号，再从班级名单左连接到指定场次的报名记录。左连接保留了没有报名的学生。邮箱自助注册分配考生编号，校内学号由考务人员录入。

| 关系 | 主键、外键与约束 |
| --- | --- |
| users | id 主键，登录名、邮箱及学生学号或考生编号唯一 |
| registration_codes | 邮箱主键，保存验证码摘要、发送和到期时间、验证次数 |
| exams | id 主键，teacher_id 外键，约束报名和考试时间顺序 |
| exam_class_scope | exam_id 主键，class_id 外键。旧场次和公开场次没有范围记录 |
| registrations | id 主键，student_id 和 exam_id 外键，两列联合唯一 |
| orders | id 主键，registration_id 外键。部分唯一索引约束每条报名最多有一张待付或已付订单 |
| grades | registration_id 兼作主键和外键，分数范围 0–100 |
| grade_activity | id 主键，场次、教师和报名外键。录分与发布用同一事务写入活动记录 |
| classes、class_members | 教师与班级名联合唯一，名单的班级和学号联合唯一 |
| exam_statistics | 每场聚合待付及已确认报名数、已缴费数量和成功订单金额 |

## HTTP 链路

代理配置、师生登录、弱网与成绩发布的验收见 [网络与登录验收](network.md)。

| 入口 | 行为 |
| --- | --- |
| POST /login、POST /teacher/login、POST /logout | 校验学生或教师角色，创建或撤销会话 |
| GET /register、POST /register/code、POST /register | 展示注册、发送邮箱验证码、验证后创建学生账号 |
| GET /student/exams | 筛选、分页或请求 HTML 列表片段 |
| GET /student/registrations/{id}/ticket | 仅本人、已确认且有已付款订单的报名可展示凭证 |
| GET /student/external/{exam}/{action} | 通过固定考试编号和动作查找 HTTPS 目的地，显示确认页 |
| GET /teacher/grade-review、POST /teacher/publish | 核对本场次成绩，验证教师密码、会话及版本后发布并写入活动记录 |
| POST /account/password、POST /account/sessions | 验证当前密码后改密，或保留当前会话并退出其余会话 |
| POST /student/exams/{exam}/register | 在事务内校验报名资格、时间与余位，完成报名和占位 |
| POST /student/pay/{id}/open | 使用本地订单金额生成支付订单。微信模式返回自有页面展示的二维码 |
| GET /student/pay/{id}/status | 读取当前学生本人订单的本地状态 |
| POST /student/pay/{id}/sync | 已打开的真实订单可向微信查询 |
| POST /payments/wechat/notify | 对原始通知验签、解密、核对订单并更新状态 |
| GET /student/scores | 按登录学生和场次查已发布成绩，可再核对报名号 |
| /teacher/* | 当前教师的场次、报名、成绩、班级及统计。CSV 沿用页面筛选口径 |

## 网络与支付安全

- 登录、报名、创建订单、成绩修改和发布为 POST。有浏览器来源头时核验同源，同时校验随机 CSRF 令牌。学生只能读取本人的报名与订单，教师的数据库查询按所属场次或班级过滤。
- 登录使用加盐 PBKDF2-HMAC-SHA256，会话和找回令牌存哈希。真实支付站点使用 HTTPS、Secure/HttpOnly/SameSite Cookie、固定 Host、CSP、禁止被嵌入及登录与查单限流。
- 订单金额按整数分从考试价格写入数据库。微信下单请求由官方 SDK 使用商户证书私钥签名。响应和通知使用配置的微信支付公钥验签，通知再用 APIv3 密钥解密。
- 支付成功时核对商户、AppID、Native 类型、商户订单号、币种、应付金额和渠道交易号。订单和报名在一个事务内确认，重复通知只确认一次。用户支付按钮和页面轮询只读取后端已确认的结果。
- 微信订单的后台核对任务在请求网关前入库，重启后继续执行。到期释放考位前先向微信核对订单。若已付款，先确认报名。若微信订单仍未支付，则关单后释放考位。对于曾尝试下单但尚未保存付款码的订单，至少在到期两分钟后按微信明确返回的订单不存在处理。有过付款码的异常订单保持待核对。支付截止不足 90 秒的场次不再新建微信订单，以留出微信的最短有效期。
- 班级专场要求教务核验的班级分配和班级名单。报名时在占位事务内校验，教师读取或修改场次时共同校验场次负责人和班级授权。参见 [教师和学生之间的授权关系](authorization.md)。
- 注册验证码绑定当前浏览器与目标邮箱，10 分钟内有效，最多验证 5 次。注册和验证码核销在同一事务完成。
- 用户名与密码找回均通过开户邮箱完成，数据库仅保存不可逆密码哈希。统一找回提示和频率限制降低账号枚举及邮件骚扰风险。

[微信支付开发指引](https://pay.wechatpay.cn/doc/v3/merchant/4012791891) · [微信支付回调](https://pay.wechatpay.cn/doc/v3/merchant/4012791882) · [OWASP 授权核验](https://cheatsheetseries.owasp.org/cheatsheets/Authorization_Cheat_Sheet.html)

## 同类产品对照

| 参考 | 本项目落地 |
| --- | --- |
| Student Exam System 将考试、报名和成绩作为独立业务记录 | 承接现有 SQLite 模型，在学生端按报名状态显示下一步。 [GitHub](https://github.com/anndjella/student-exam-system) |
| Exam_registration 在缴费确认后提供考场凭证 | 增加校内准考凭证，数据库同时检查报名归属、报名状态和已付款订单。 [GitHub](https://github.com/Gnani333/Exam_registration) |
| Moodle 支持录分完成后统一发布 | 教师先看人数、录分完整性与最新操作，再确认发布。服务端签名绑定教师、场次和成绩版本，数据库事务复查版本和发布条件。 [Moodle 成绩可见性](https://docs.moodle.org/501/en/Grade_hiding) |
| OWASP 建议使用服务端目标映射及跳转确认页 | 官方目录以考试编号查询固定 HTTPS 地址。确认页展示域名，链接不发送来源信息，也不接受用户提供的目标 URL。 [OWASP 跳转安全](https://cheatsheetseries.owasp.org/cheatsheets/Unvalidated_Redirects_and_Forwards_Cheat_Sheet.html) |

成绩活动记录包含操作类型、教师 ID、时间、场次和必要的报名编号。分数、凭据和表单内容不写入活动记录。当前审计位于应用数据库，拥有数据库写权限的运维人员仍可修改底层数据。 [OWASP 日志指南](https://cheatsheetseries.owasp.org/cheatsheets/Logging_Cheat_Sheet.html)

## 查询性能

场次列表按时间稳定排序，按地区和考点筛选时使用复合索引。页面只请求当前页，并批量查询本人在该页的报名记录。切页时保留表头、行位和分页按钮位置，浏览器后退能还原条件。请求失败时保留已显示的场次，并允许重试。查分直接按学生与场次的唯一键定位报名。

在 SQLite 客户端打开演示数据库，可执行以下查询查看索引使用情况：

~~~sql
EXPLAIN QUERY PLAN SELECT id FROM exams
WHERE region = '潍坊市' AND venue = '潍坊考点'
ORDER BY starts_at, id LIMIT 5;

EXPLAIN QUERY PLAN SELECT id FROM registrations
WHERE student_id = 2 AND exam_id = 'EX-2608';
~~~

## 与安徽自考系统的比较

都包含在线报名、费用确认和成绩查询。安徽自考一次可选多门课，还涉及新生照片审核、准考证与成绩复核。课程系统采用一条报名对应一个考试场次，以班级名单为核验对象。 [安徽自考报名说明](https://www.wuhu.gov.cn/openness/public/6596211/41280250.html) · [安徽自考成绩复核说明](https://www.ahcy.gov.cn/foundPolicy/policyInterpretDetail.html?id=0f13b64d670a42baa6d91e4a5cefe9db)
