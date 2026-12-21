# Sets up a throwaway Windows machine for the account isolation test: a standard local account, its
# password in this user's credential store, a gate and a policy that account can only read, and a
# work folder it can read and one beside it that it can write. Usage: account-isolation-setup.ps1 ACCOUNT GATE_BINARY, from the checkout.
# Writes the test's variables to the file GITHUB_ENV names; never to its own output.
param([Parameter(Mandatory)][string]$Account, [Parameter(Mandatory)][string]$Gate)
$ErrorActionPreference = 'Stop'
$root = Join-Path $env:ProgramData 'ada-test'

$bytes = New-Object byte[] 16
[Security.Cryptography.RandomNumberGenerator]::Create().GetBytes($bytes)
$password = 'Aa1-' + [BitConverter]::ToString($bytes).Replace('-', '')
Write-Host "::add-mask::$password"
New-LocalUser -Name $Account -Password (ConvertTo-SecureString $password -AsPlainText -Force) -AccountNeverExpires | Out-Null
Add-LocalGroupMember -Group Users -Member $Account

New-Item -ItemType Directory -Force "$root\bin", "$root\etc", "$root\work" | Out-Null
Copy-Item $Gate "$root\bin\adanext-exec.exe"
'{"version":1,"rules":[{"name":"ada-test-refuse","match":"refuse-me","decision":"refuse"}]}' | Set-Content -Encoding ascii "$root\etc\policy.json"
# Administrators and the system in full, ordinary users to read and run, nothing inherited from above.
icacls $root /inheritance:r /grant '*S-1-5-32-544:(OI)(CI)F' '*S-1-5-18:(OI)(CI)F' '*S-1-5-32-545:(OI)(CI)RX' | Out-Null
if ($LASTEXITCODE) { throw "icacls failed with $LASTEXITCODE" }
# A second work folder the account may write, for the test with isolation.write on.
New-Item -ItemType Directory -Force "$root\work-write" | Out-Null
icacls "$root\work-write" /grant "${Account}:(OI)(CI)M" | Out-Null
if ($LASTEXITCODE) { throw "icacls failed with $LASTEXITCODE" }

$password | go run ./cmd/ada isolation password $Account
if ($LASTEXITCODE) { throw "keeping the password failed with $LASTEXITCODE" }

Add-Content -Encoding utf8 $env:GITHUB_ENV @(
  "ADA_TEST_ACCOUNT=$Account"
  "ADA_TEST_ACCOUNT_GATE=$root\bin\adanext-exec.exe"
  "ADA_TEST_ACCOUNT_POLICY=$root\etc\policy.json"
  "ADA_TEST_ACCOUNT_WORK=$root\work"
)
