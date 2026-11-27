rem A one-click way to start the tool on Windows.
rem
rem The whole program is the .exe beside this file: it serves the UI on
rem 127.0.0.1:8080 and needs no installation, no runtime and no account. This
rem script exists only so that double-clicking starts it and leaves the window
rem showing the log for anyone who wants to watch it work. The page is opened by
rem the program itself, which is why this script does not launch a browser of its
rem own: one tab, opened after the server is actually listening.
rem
rem Run `ncm-studio.bat -dir D:\music -workers 4` for anything more.

@echo off
setlocal
cd /d "%~dp0"

set "EXE="
for %%F in ("ncm-studio.exe") do if exist "%%~fF" set "EXE=%%~fF"
if not defined EXE (
  echo ncm-studio.exe was not found next to this file.
  echo Keep the .exe and this .bat together and try again.
  pause
  exit /b 1
)

rem The port can be overridden. If it is taken the program walks forward on its
rem own, so this is a starting point rather than a hard requirement.
set "PORT=8080"
if not "%NCM_STUDIO_PORT%"=="" set "PORT=%NCM_STUDIO_PORT%"

echo Starting ncm-studio on http://127.0.0.1:%PORT%
echo Close this window (or press Ctrl-C) to stop it.
echo.

"%EXE%" -port %PORT% %*
set "CODE=%ERRORLEVEL%"

rem A non-zero exit means the program could not start at all; a port conflict is
rem no longer one of those, since it now moves to the next free one. Saying so
rem beats a window that closes before anyone can read it.
if not "%CODE%"=="0" (
  echo.
  echo ncm-studio exited with code %CODE%.
  echo The reason is in the lines above.
  pause
)
endlocal
