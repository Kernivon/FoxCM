@echo off
setlocal
cd /d "%~dp0"
set "VERSION=3.0.0"
if exist VERSION set /p VERSION=<VERSION

if not exist build mkdir build
go build -trimpath -buildvcs=false -ldflags "-s -w -X foxcm/internal/foxcm.Version=%VERSION%" -o build\foxcm.exe ./cmd/foxcm
if errorlevel 1 exit /b 1

if exist build\static rmdir /s /q build\static
xcopy /E /I /Y static build\static >nul
if exist build\static\uploads rmdir /s /q build\static\uploads
if exist build\templates rmdir /s /q build\templates
xcopy /E /I /Y internal\foxcm\templates build\templates >nul
copy /Y config.env build\config.env >nul
copy /Y README.md build\README.md >nul
copy /Y LICENSE build\LICENSE >nul
copy /Y VERSION build\VERSION >nul

echo Build completed: build\foxcm.exe (FoxCM %VERSION%)
