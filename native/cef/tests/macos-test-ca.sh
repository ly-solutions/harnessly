#!/usr/bin/env bash
# The disposable Actions runner trusts a fresh issuer for the loopback test hub.
set -euo pipefail

mode=$1
dir=$2
keychain=/Library/Keychains/System.keychain
if [ "$mode" = remove ]; then
  [ -f "$dir/ca.pem" ] || exit 0
  sudo security remove-trusted-cert -d "$dir/ca.pem"
  exit 0
fi
[ "$mode" = install ]

umask 077
mkdir "$dir"
cd "$dir"
cat > ca.cnf <<'CONFIG'
[req]
prompt = no
distinguished_name = ca
x509_extensions = extensions
[ca]
CN = Harnessly desktop CI Root
[extensions]
basicConstraints = critical,CA:TRUE
keyUsage = critical,keyCertSign,cRLSign
subjectKeyIdentifier = hash
CONFIG
cat > leaf.cnf <<'CONFIG'
[extensions]
basicConstraints = critical,CA:FALSE
keyUsage = critical,digitalSignature,keyEncipherment
extendedKeyUsage = serverAuth
subjectAltName = IP:127.0.0.1
CONFIG
openssl req -new -x509 -nodes -days 2 -newkey rsa:2048 -config ca.cnf -keyout ca.key -out ca.pem
openssl req -new -nodes -newkey rsa:2048 -subj '/CN=127.0.0.1' -keyout hub.key -out hub.csr
openssl x509 -req -in hub.csr -CA ca.pem -CAkey ca.key -CAcreateserial -days 2 -sha256 \
  -extfile leaf.cnf -extensions extensions -out hub.pem
rm ca.key
sudo security add-trusted-cert -d -r trustRoot -k "$keychain" ca.pem
