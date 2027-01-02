#!/bin/sh
# Creates the certificates of the HTTPS control sockets that the tests use.
set -eu

mkdir -p "$(dirname "$0")/certs"
cd "$(dirname "$0")/certs"

authority() {
	openssl req -x509 -newkey rsa:2048 -nodes -days 3650 -subj "/CN=$2" \
		-addext "keyUsage=critical,keyCertSign" -keyout "$1.key" -out "$1.pem"
}

certificate() {
	openssl req -newkey rsa:2048 -nodes -subj "/CN=$1" -keyout "$1.key" -out "$1.csr"
	printf 'subjectAltName=IP:127.0.0.1\nextendedKeyUsage=%s\n' "$3" >"$1.ext"
	openssl x509 -req -days 3650 -in "$1.csr" -CA "$2.pem" -CAkey "$2.key" -CAcreateserial \
		-extfile "$1.ext" -out "$1.pem"
	rm "$1.csr" "$1.ext"
}

authority other-ca "Other test CA"
certificate other-client other-ca clientAuth
authority ca "Test CA"
certificate client ca clientAuth
certificate server ca serverAuth
