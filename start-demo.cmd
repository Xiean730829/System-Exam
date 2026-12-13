@echo off
setlocal
cd /d "%~dp0"
set "EXAM_PAYMENT_MODE=mock"
set "EXAM_DB=data\campus-demo-v2.db"
set "EXAM_ADDR=127.0.0.1:8080"
set "EXAM_ORIGIN=http://127.0.0.1:8080"
set "EXAM_TRUST_PROXY=0"
set "EXAM_TOTP_KEY_FILE="
set "EXAM_SMTP_ADDR="
echo Student: http://127.0.0.1:8080/login
echo Teacher: http://127.0.0.1:8080/teacher/login
echo Close this window to stop the local demo.
if exist "%~dp0System-Exam.exe" (
  "%~dp0System-Exam.exe" -demo
) else (
  go run ./cmd/system-exam -demo
)
if errorlevel 1 pause
endlocal
