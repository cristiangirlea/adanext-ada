#!/bin/bash
# Sets up a throwaway machine for the account isolation test: a second account, a gate and a policy
# only root can change, a work folder that account can read, and a sudo rule for the gate alone.
# Usage: account-isolation-setup.sh OWNER ACCOUNT GATE_BINARY. Prints the test's variables as NAME=value.
set -eu
owner=$1 account=$2 gate=$3
# Standard output carries the variables alone: what the tools below print goes to standard error.
exec 3>&1 1>&2
if [ "$(uname -s)" = Darwin ]; then
  sysadminctl -addUser "$account" -password "Aa1-$(openssl rand -hex 16)" >/dev/null 2>&1
else
  useradd -m "$account"
fi
group=$(id -gn "$account")
# The account must not reach the owner's home; on macOS every account shares its group.
chmod 700 "$(eval echo "~$owner")"
# Hosted images differ in which system folders everyone can write: take the first whose whole real
# path only root can change, as Ada will demand of the gate and the policy.
root_only() {
  p=$(cd "$1" 2>/dev/null && pwd -P) || return 1
  while :; do
    [ -n "$(find "$p" -maxdepth 0 -user 0 ! -perm -020 ! -perm -002)" ] || return 1
    [ "$p" = / ] && return 0
    p=$(dirname "$p")
  done
}
base=
for parent in /opt /usr/local /var/lib; do
  if root_only "$parent"; then base=$(cd "$parent" && pwd -P)/ada-test; break; fi
done
[ -n "$base" ] || { echo "no system folder that only root can change" >&2; exit 1; }
install -d -o root -g 0 -m 755 "$base" "$base/bin" "$base/etc"
install -o root -g 0 -m 755 "$gate" "$base/bin/adanext-exec"
printf '%s\n' '{"version":1,"rules":[{"name":"ada-test-refuse","match":"refuse-me","decision":"refuse"}]}' > "$base/etc/policy.json"
chown root:0 "$base/etc/policy.json"; chmod 644 "$base/etc/policy.json"
install -d -o "$owner" -g "$group" -m 750 "$base/work"
echo "$owner ALL=($account) NOPASSWD: $base/bin/adanext-exec" > /etc/sudoers.d/ada-test
chmod 440 /etc/sudoers.d/ada-test
visudo -c
echo "ADA_TEST_ACCOUNT=$account" >&3
echo "ADA_TEST_ACCOUNT_GATE=$base/bin/adanext-exec" >&3
echo "ADA_TEST_ACCOUNT_POLICY=$base/etc/policy.json" >&3
echo "ADA_TEST_ACCOUNT_WORK=$base/work" >&3
