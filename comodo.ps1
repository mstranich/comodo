<#
.SYNOPSIS
    comodo.ps1 - Gestor de ComfyUI para Windows.
.DESCRIPTION
    Shim del gestor, que esta escrito en Go (cmd/comodo, internal/). Compila
    bin\comodo.exe si falta o si el codigo es mas nuevo, y le pasa todos los
    argumentos tal cual. El codigo de salida es el del ejecutable.
.EXAMPLE
    .\comodo.ps1 pre-requisites --dry
    .\comodo.ps1 probe
    .\comodo.ps1 provision apply
    .\comodo.ps1 start --lowvram
#>

# Sin [CmdletBinding()] ni param(): PowerShell interpretaria flags como
# -Verbose o -Debug en vez de pasarlos al gestor.
$ErrorActionPreference = 'Stop'

$exe = Join-Path $PSScriptRoot 'bin\comodo.exe'

function Test-NeedsBuild {
    if (-not (Test-Path -LiteralPath $exe)) { return $true }
    $built = (Get-Item -LiteralPath $exe).LastWriteTimeUtc
    $sources = @(Get-Item -LiteralPath (Join-Path $PSScriptRoot 'go.mod'), (Join-Path $PSScriptRoot 'go.sum') -ErrorAction SilentlyContinue)
    foreach ($dir in @('cmd', 'internal')) {
        $sources += @(Get-ChildItem -LiteralPath (Join-Path $PSScriptRoot $dir) -Filter '*.go' -Recurse -File -ErrorAction SilentlyContinue)
    }
    return [bool](@($sources | Where-Object { $_.LastWriteTimeUtc -gt $built }).Count)
}

if (Test-NeedsBuild) {
    $go = Get-Command go -ErrorAction SilentlyContinue
    if (-not $go) {
        if (Test-Path -LiteralPath $exe) {
            Write-Warning "El codigo cambio pero Go no esta en PATH; se usa el bin\comodo.exe existente."
        } else {
            Write-Host "[ERR ] Falta bin\comodo.exe y Go no esta instalado para compilarlo." -ForegroundColor Red
            Write-Host "       Instala Go con: winget install --id GoLang.Go -e" -ForegroundColor Cyan
            exit 1
        }
    } else {
        Push-Location $PSScriptRoot
        try {
            & $go.Source build -o $exe ./cmd/comodo
            $buildCode = $LASTEXITCODE
        } finally {
            Pop-Location
        }
        if ($buildCode -ne 0) {
            Write-Host "[ERR ] No se pudo compilar el gestor (go build)." -ForegroundColor Red
            exit 1
        }
    }
}

$env:COMODO_ROOT = $PSScriptRoot
& $exe @args
exit $LASTEXITCODE
