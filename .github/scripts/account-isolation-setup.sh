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
install -d -o root -g 0 -m 755 /opt/ada-test /opt/ada-test/bin /opt/ada-test/etc
install -o root -g 0 -m 755 "$gate" /opt/ada-test/bin/adanext-exec
printf '%s\n' '{"version":1,"rules":[{"name":"ada-test-refuse","match":"refuse-me","decision":"refuse"}]}' > /opt/ada-test/etc/policy.json
chown root:0 /opt/ada-test/etc/policy.json; chmod 644 /opt/ada-test/etc/policy.json
install -d -o "$owner" -g "$group" -m 750 /opt/ada-test/work
echo "$owner ALL=($account) NOPASSWD: /opt/ada-test/bin/adanext-exec" > /etc/sudoers.d/ada-test
chmod 440 /etc/sudoers.d/ada-test
visudo -c
echo "ADA_TEST_ACCOUNT=$account" >&3
echo "ADA_TEST_ACCOUNT_GATE=/opt/ada-test/bin/adanext-exec" >&3
echo "ADA_TEST_ACCOUNT_POLICY=/opt/ada-test/etc/policy.json" >&3
echo "ADA_TEST_ACCOUNT_WORK=/opt/ada-test/work" >&3
