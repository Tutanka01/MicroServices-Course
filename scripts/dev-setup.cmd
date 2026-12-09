@echo off
rem Windows entry point of scripts\dev-setup.ps1: runs it without changing the execution policy.
rem Uses PowerShell 7 (pwsh) when installed, else the Windows PowerShell 5.1 built into Windows.
setlocal
where pwsh >nul 2>nul
if %errorlevel%==0 (
    pwsh -NoLogo -NoProfile -ExecutionPolicy Bypass -File "%~dp0dev-setup.ps1" %*
) else (
    powershell -NoLogo -NoProfile -ExecutionPolicy Bypass -File "%~dp0dev-setup.ps1" %*
)
exit /b %errorlevel%
