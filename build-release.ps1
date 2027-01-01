param(
    [string]$Version = ""
)

$ErrorActionPreference = "Stop"
$Root = Split-Path -Parent $MyInvocation.MyCommand.Path
Set-Location $Root

$Arguments = @("run", "./tools/release", "-root", ".")
if ($Version -ne "") {
    $Arguments += @("-version", $Version)
}

& go @Arguments
if ($LASTEXITCODE -ne 0) {
    exit $LASTEXITCODE
}
