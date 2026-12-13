# 教师和学生之间的授权关系

## 如何判断老师能管理哪些学生

学校侧核验教师身份，并依据教务排课、任课安排和学生名单作出授权。操作员从受限的服务器终端导入这份名单，记录教务审批编号。系统用教师账号 ID、已核验的班级 ID 和学生的校内学号匹配，由服务端完成判断。教师登录后只能看到教务为其分配的教学班。

学生的校内学号由操作员核验后建号。学生自助注册时取得系统分配的考生编号，无法用自填学号取得校内班级资格。导入前应确认学号属于当前学生，同学号在系统内对应唯一账号。

| 谁 | 可以做什么 | 权限依据 |
| --- | --- | --- |
| 任课教师 | 查看分配给自己的学生名单，针对该班创建专场 | 已核验的班级分配 |
| 场次负责人 | 查看该场次报名和缴费状态，录入、核对、发布成绩，另获相应授权后导出名单或成绩 | 场次负责人账号和当前场次权限。班级专场还要有对应班级权限 |
| 公开考试负责人 | 创建公开场次，管理分配给自己的公开场次 | 教务单独授予的公开考试权限。班级授权不产生这项权限 |
| 学生 | 查看本人订单、已发布的成绩和凭证。进入班级专场需在当前名单内 | 本人身份、已核验的名单或已经取得的场次报名记录 |
| 考务操作员 | 建号、核验并替换班级名单、变更教师、撤权和交接场次 | 服务器权限和学校审批记录。操作与审批编号写入权限审计表 |

系统按一个教学班当前由一位负责人管理来实现。不同课程由不同教师授课时，可分别建教学班并分配各自名单。授课资格和考务职责分别授权。查询、导出和提交成绩都按当前授权核验。教师移动或撤权后，原会话访问相关班级或场次也会被拒绝。

## 人员变动和历史数据

- 学生调班时，操作员按新名单覆盖原名单。学生失去原班的新报名资格，已经产生的本人订单、报名和成绩记录继续有效。
- 换老师时，操作员用同一个班级编号重新分配。原教师立即失去该班和对应班级专场的访问权限。新教师可查看现任班级名单，也可创建新的专场。旧场次逐一经审批交接后，接手人才能查看历史报名、缴费和成绩。
- 班级撤权和名单变更不删除订单。学生可查询原订单，支付核对仍可完成。历史场次的支付和成绩由有明确场次权限的负责人管理。
- 正式旧库内自填的班级和未复核的场次默认关闭访问。先核验并导入名单，再逐场审批交接。负责人未变更时，也用同一教师登录名完成一次场次复核。新演示库首次初始化时才为指定样例授予导出权。旧演示库若缺少任期，可改用新的演示库，或按相同流程重新核验。
- 从旧备份恢复时，先根据事故后的教务记录补核授权、撤权与交接，再对外开放。恢复旧快照可能恢复此前的授课关系。

## 操作员命令

使用已有的正式数据库，配置正确的 `EXAM_DB` 和 `EXAM_PAYMENT_MODE`。名单是 UTF-8 CSV，表头为 `学号,姓名`，每次提供整个班级的已核验名单。`-ref` 填审批或变更单编号。审批记录和原始名单按学校的方式保存。

```powershell
go run ./cmd/system-exam permissions list
go run ./cmd/system-exam permissions assign-class -teacher teacher01 -name "计科 2401 班" -roster .\approved-roster.csv -ref SCHOOL-2026-001
go run ./cmd/system-exam permissions assign-class -class-id 12 -teacher teacher02 -roster .\approved-roster.csv -ref SCHOOL-2026-002
go run ./cmd/system-exam permissions handoff-exam -exam EX-2601 -teacher teacher02 -ref SCHOOL-2026-003
go run ./cmd/system-exam permissions revoke-class -class-id 12 -ref SCHOOL-2026-004
go run ./cmd/system-exam permissions grant-campus -teacher teacher01 -ref SCHOOL-2026-005
go run ./cmd/system-exam permissions revoke-campus -teacher teacher01 -ref SCHOOL-2026-006
```

班级编号和场次编号可从 `permissions list` 获取。审计表 `authority_activity` 保存权限动作、对象、前后教师、审批编号和时间。使用独立的操作系统账户留存操作员身份。演示端仍提供班级和名单编辑，用来体验班级场次。

参考 [OWASP 授权指南](https://cheatsheetseries.owasp.org/cheatsheets/Authorization_Cheat_Sheet.html)。
