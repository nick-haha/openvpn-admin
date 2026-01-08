#!/bin/bash

# 接收第三个参数作为 DATA_DIR，默认为 /etc/openvpn
DATA_DIR="${3:-/etc/openvpn}"
DATA_DIR=$(readlink -f "$DATA_DIR")

SERVER_DIR="${DATA_DIR}/server"
EASYRSA_DIR="${SERVER_DIR}/easy-rsa"
PKI_DIR="${EASYRSA_DIR}/pki"

COMMAND=$1
USERNAME=$2

if [ ! -d "$EASYRSA_DIR" ]; then
    echo "Error: EasyRSA not found at $EASYRSA_DIR"
    exit 1
fi

create_user() {
    cd "$EASYRSA_DIR" || exit 1
    export EASYRSA_BATCH=1
    ./easyrsa build-client-full "$USERNAME" nopass > /dev/null 2>&1
    
    cat <<EOF
<ca>
$(cat "${SERVER_DIR}/ca.crt")
</ca>
<cert>
$(sed -ne '/-BEGIN CERTIFICATE-/,/-END CERTIFICATE-/p' < "${PKI_DIR}/issued/${USERNAME}.crt")
</cert>
<key>
$(cat "${PKI_DIR}/private/${USERNAME}.key")
</key>
<tls-auth>
$(cat "${SERVER_DIR}/tc.key")
</tls-auth>
EOF
}

revoke_user() {
    cd "$EASYRSA_DIR" || exit 1
    export EASYRSA_BATCH=1
    echo yes | ./easyrsa revoke "$USERNAME" > /dev/null 2>&1
    ./easyrsa gen-crl > /dev/null 2>&1
    cp "${PKI_DIR}/crl.pem" "${SERVER_DIR}/crl.pem"
    chmod 644 "${SERVER_DIR}/crl.pem"
}

case "$COMMAND" in
    create) create_user ;;
    revoke) revoke_user ;;
esac
