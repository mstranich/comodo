<#
.SYNOPSIS
    comfy.ps1 - Alias de comodo.ps1.
.DESCRIPTION
    Permite invocar todas las capacidades del gestor con .\comfy.ps1.
#>

& (Join-Path $PSScriptRoot "comodo.ps1") @args
# Propagar el codigo de salida para que el alias sea equivalente al original.
exit $LASTEXITCODE
