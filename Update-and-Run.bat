@echo off
setlocal EnableExtensions DisableDelayedExpansion
rem Install beside this script, even if the caller is in another directory.
for %%I in ("%~dp0.") do set "app=%%~fI"
set "stage=%app%\.rollsend-download-%RANDOM%-%RANDOM%"
set "asset=https://github.com/Gokulln10/Rollsend/releases/latest/download/Rollsend-Windows-x64.zip"
rem Let Windows PowerShell discover its own modules even when launched by PowerShell 7.
set "PSModulePath="

echo Downloading the latest public Rollsend release...
mkdir "%stage%" || goto failed
"%SystemRoot%\System32\WindowsPowerShell\v1.0\powershell.exe" -NoProfile -NonInteractive -Command ^
  "$ErrorActionPreference = 'Stop'; $ProgressPreference = 'SilentlyContinue';" ^
  "[Net.ServicePointManager]::SecurityProtocol = [Net.SecurityProtocolType]::Tls12;" ^
  "$zip = Join-Path $env:stage 'Rollsend.zip';" ^
  "$checksum = $zip + '.sha256';" ^
  "Invoke-WebRequest -UseBasicParsing -TimeoutSec 60 -Uri ($env:asset + '.sha256') -OutFile $checksum;" ^
  "Invoke-WebRequest -UseBasicParsing -TimeoutSec 180 -Uri $env:asset -OutFile $zip;" ^
  "$expected = ((Get-Content -LiteralPath $checksum -Raw).Trim() -split '\s+')[0];" ^
  "if ((Get-FileHash -LiteralPath $zip -Algorithm SHA256).Hash -ne $expected) { throw 'Release checksum mismatch. Please try again.' };" ^
  "Expand-Archive -LiteralPath $zip -DestinationPath $env:stage;" ^
  "foreach ($name in 'Rollsend.exe','NOTICE.txt','START-HERE.txt') { if (!(Test-Path -LiteralPath (Join-Path $env:stage $name) -PathType Leaf)) { throw ('Missing release file: ' + $name) } }"
if errorlevel 1 (
    echo Download or verification failed. Check your connection and try again.
    goto cleanup
)

move /y "%stage%\Rollsend.exe" "%app%\Rollsend.exe" >nul
if errorlevel 1 (
    echo Close the existing Rollsend receiver and check folder permissions.
    goto cleanup
)
move /y "%stage%\NOTICE.txt" "%app%\NOTICE.txt" >nul || goto cleanup
move /y "%stage%\START-HERE.txt" "%app%\START-HERE.txt" >nul || goto cleanup
rmdir /s /q "%stage%"
if /i "%~1"=="--download-only" exit /b 0

echo Starting "%app%\Rollsend.exe"...
rem Keep startup errors visible in this console. --local is for single-PC tests.
set "mode="
if /i "%~1"=="--local" set "mode=-local"
"%app%\Rollsend.exe" %mode%
if errorlevel 1 goto failed
exit /b 0

:cleanup
rmdir /s /q "%stage%"
:failed
echo Rollsend was not started.
if /i not "%~1"=="--download-only" if /i not "%~1"=="--local" pause
exit /b 1
