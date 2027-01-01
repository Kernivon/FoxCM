@echo off
set DIST=./build
mkdir -p %DIST%
go build -o %DIST%\foxcm.exe -ldflags "-w -s"
echo "Build completed: %DIST%\foxcm.exe"
