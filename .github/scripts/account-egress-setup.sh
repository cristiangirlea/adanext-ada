#!/bin/bash
# Sets up the account isolation test's network rules on a throwaway machine, as docs/security.md
# tells a user to: the account reaches the proxy's loopback port and nothing else, and sudo passes
# it the proxy's address. Usage: account-egress-setup.sh ACCOUNT PORT. Prints the test's variable.
set -eu
account=$1 port=$2
exec 3>&1 1>&2
if [ "$(uname -s)" = Darwin ]; then
  printf 'pass out quick proto tcp from any to 127.0.0.1 port %s user %s\nblock return out quick proto { tcp udp } user %s\n' \
    "$port" "$account" "$account" | pfctl -a com.apple/ada-egress -f -
  pfctl -E
else
  iptables -I OUTPUT 1 -m owner --uid-owner "$account" -j REJECT
  iptables -I OUTPUT 1 -m owner --uid-owner "$account" -d 127.0.0.1 -p tcp --dport "$port" -j ACCEPT
  ip6tables -I OUTPUT 1 -m owner --uid-owner "$account" -j REJECT
fi
echo "Defaults>$account env_keep += \"HTTPS_PROXY https_proxy HTTP_PROXY http_proxy ALL_PROXY all_proxy\"" > /etc/sudoers.d/ada-egress
chmod 440 /etc/sudoers.d/ada-egress
visudo -c
echo "ADA_TEST_ACCOUNT_PROXY_PORT=$port" >&3
