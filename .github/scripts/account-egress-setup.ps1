# Sets up the account isolation test's network rule on a throwaway Windows machine, as
# docs/security.md tells a user to: the account's connections are blocked, except on loopback,
# which Windows does not filter. Usage: account-egress-setup.ps1 ACCOUNT PORT.
# Writes the test's variable to the file GITHUB_ENV names.
param([Parameter(Mandatory)][string]$Account, [Parameter(Mandatory)][int]$Port)
$ErrorActionPreference = 'Stop'
Set-NetFirewallProfile -All -Enabled True
$sid = (Get-LocalUser -Name $Account).SID.Value
New-NetFirewallRule -DisplayName "$Account has no network" -Direction Outbound -Action Block -LocalUser "D:(A;;CC;;;$sid)" | Out-Null
Add-Content -Encoding utf8 $env:GITHUB_ENV "ADA_TEST_ACCOUNT_PROXY_PORT=$Port"
