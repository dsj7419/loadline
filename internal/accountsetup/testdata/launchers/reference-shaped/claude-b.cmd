@echo off
rem Starts Claude Code with the second account.
rem Skills, plugins and history are the first account's, through links.
setlocal
set "CLAUDE_CONFIG_DIR=%USERPROFILE%\.claude-b"
"%~dp0claude.exe" --settings "%USERPROFILE%\.claude\settings.json" %*
exit /b %ERRORLEVEL%
