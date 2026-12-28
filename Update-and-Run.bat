@echo off
setlocal EnableExtensions DisableDelayedExpansion
set "repo=github.com/Gokulln10/Rollsend"
rem Resolve the cloned folder even when started from a different directory.
for %%I in ("%~dp0.") do set "app=%%~fI"
set "stage=%app%\.rollsend-download-%RANDOM%-%RANDOM%"
set "runId="
set "GH_PROMPT_DISABLED=1"

where gh.exe >nul 2>&1
if errorlevel 1 (
    echo Install GitHub CLI with: winget install --id GitHub.cli -e
    echo Then open a new terminal and run: gh auth login --hostname github.com
    goto failed
)

echo Checking the latest successful Windows build on main...
mkdir "%stage%" || goto failed
gh.exe run list --repo "%repo%" --workflow windows.yml --branch main --status success --limit 1 --json databaseId --jq ".[0].databaseId // empty" > "%stage%\run.txt"
if errorlevel 1 (
    echo Check your network and repository access. Sign in with: gh auth login --hostname github.com
    goto cleanup
)
set /p "runId=" < "%stage%\run.txt"
if not defined runId (
    echo No successful Windows build found on main.
    goto cleanup
)

echo Downloading Rollsend-Windows-x64 from run %runId%...
gh.exe run download "%runId%" --repo "%repo%" --name Rollsend-Windows-x64 --dir "%stage%"
if errorlevel 1 (
    echo Download failed. If the artifact expired, run Build Windows again on GitHub.
    goto cleanup
)
if not exist "%stage%\Rollsend.exe" (
    echo The download did not contain Rollsend.exe.
    goto cleanup
)
move /y "%stage%\Rollsend.exe" "%app%\Rollsend.exe" >nul
if errorlevel 1 (
    echo Close the existing Rollsend receiver and try again.
    goto cleanup
)
move /y "%stage%\NOTICE.txt" "%app%\NOTICE.txt" >nul
move /y "%stage%\START-HERE.txt" "%app%\START-HERE.txt" >nul
rmdir /s /q "%stage%"
if /i "%~1"=="--download-only" exit /b 0

echo Starting "%app%\Rollsend.exe"...
start "Rollsend" /D "%app%" "%app%\Rollsend.exe"
if errorlevel 1 goto failed
exit /b 0

:cleanup
rmdir /s /q "%stage%"
:failed
echo Rollsend was not started.
if /i not "%~1"=="--download-only" pause
exit /b 1
