@echo off
REM Logon autostart (P0-4): ensure sandboxd control plane, then start pieqi if :3000 is down.
REM Invoked by %APPDATA%\Microsoft\Windows\Start Menu\Programs\Startup\pieqi-stack.cmd.
REM Keep this file pure ASCII (cmd.exe parses with OEM code page).
setlocal EnableExtensions
set "HERE=%~dp0"
powershell -NoProfile -ExecutionPolicy Bypass -File "%HERE%ensure-sandboxd.ps1" -Quiet
if errorlevel 1 exit /b 1
netstat -ano -p TCP | findstr ":3000 " | findstr "LISTENING" >nul
if not errorlevel 1 exit /b 0
set "RUNDIR=%USERPROFILE%\.pieqi\bin"
if not exist "%RUNDIR%\pieqi.exe" exit /b 1
if exist "%RUNDIR%\pieqi-detached.cmd" (
  explorer.exe "%RUNDIR%\pieqi-detached.cmd"
) else (
  cd /d "%RUNDIR%"
  start "" "%RUNDIR%\pieqi.exe"
)
exit /b 0
