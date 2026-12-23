@echo off
powershell.exe -NoProfile -NonInteractive -ExecutionPolicy RemoteSigned -File "%~dp0Save-CareerHub-Diagnostics.ps1" -OpenReport
if errorlevel 1 pause
