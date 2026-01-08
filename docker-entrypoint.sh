#!/bin/bash

# ==========================================
# OpenVPN Pro - Docker Entrypoint Script
# v1.0 Release
# ==========================================

# 1. 动态目录配置 (默认为 /etc/openvpn)
DATA_DIR="${1:-/etc/openvpn}"
# 转换为绝对路径
DATA_DIR=$(readlink -f "$DATA_DIR")
OPENVPN_DIR="$DATA_DIR"

SERVER_DIR="${OPENVPN_DIR}/server"
CLIENT_DIR="${OPENVPN_DIR}/client"
EASYRSA_SOURCE="/usr/share/easy-rsa" 
EASYRSA_DEST="${SERVER_DIR}/easy-rsa"
PKI_DIR="${EASYRSA_DEST}/pki"

echo ">>> 正在初始化容器环境 (Conf Dir: $DATA_DIR)..."

# 2. 容器网络初始化 (关键步骤：Docker 特有)
echo ">>> 配置容器网络..."

# 2.1 创建 TUN 设备节点 (Docker 容器内通常默认没有，需要手动创建)
mkdir -p /dev/net
if [ ! -c /dev/net/tun ]; then
    mknod /dev/net/tun c 10 200
    chmod 600 /dev/net/tun
fi

# 2.2 开启内核转发
echo 1 > /proc/sys/net/ipv4/ip_forward

# 2.3 配置 NAT (IPTables Masquerade)
# 获取默认网卡接口名 (通常是 eth0)
DEFAULT_IF=$(ip route | grep default | awk '{print $5}' | head -n1)
if [ -z "$DEFAULT_IF" ]; then DEFAULT_IF="eth0"; fi

echo "--> 配置 NAT 转发规则 (出口网卡: $DEFAULT_IF)..."
# 清理旧的 NAT 规则防止重复
iptables -t nat -F
# 添加规则：允许 VPN 子网 (10.8.0.0/24) 通过默认网卡上网
iptables -t nat -A POSTROUTING -s 10.8.0.0/24 -o "$DEFAULT_IF" -j MASQUERADE
# 允许 TUN 接口的流量
iptables -A INPUT -i tun0 -j ACCEPT
iptables -A FORWARD -i tun0 -j ACCEPT
iptables -A FORWARD -o tun0 -j ACCEPT

# 3. 基础文件结构检查
if [ ! -d "$EASYRSA_SOURCE" ]; then
    echo "❌ 错误: 容器内未找到 EasyRSA ($EASYRSA_SOURCE)"
    exit 1
fi

mkdir -p "$SERVER_DIR" "$CLIENT_DIR" "${OPENVPN_DIR}/uploads" "${SERVER_DIR}/backups"

# 4. 核心初始化 (仅在首次运行时执行)
if [ ! -f "${SERVER_DIR}/ca.crt" ]; then
    echo ">>> 检测到首次运行，开始初始化 PKI..."

    # 4.1 部署 EasyRSA
    if [ ! -d "$EASYRSA_DEST" ]; then
        mkdir -p "$EASYRSA_DEST"
        cp -r "$EASYRSA_SOURCE"/. "$EASYRSA_DEST/"
    fi

    cd "$EASYRSA_DEST" || exit 1

    # 4.2 配置 EC 算法 (速度快，无需 DH 文件)
    if [ ! -f "vars" ] && [ -f "vars.example" ]; then
        cp vars.example vars
        echo "set_var EASYRSA_ALGO ec" >> vars
        echo "set_var EASYRSA_CURVE secp384r1" >> vars
        echo "set_var EASYRSA_BATCH 1" >> vars
    fi

    # 4.3 生成证书
    if [ ! -d "pki" ]; then
        ./easyrsa init-pki
        
        # 临时设置 CN 环境变量生成 CA
        export EASYRSA_REQ_CN="OpenVPN-CA"
        export EASYRSA_BATCH=1
        ./easyrsa build-ca nopass 
        unset EASYRSA_REQ_CN # 必须清除，否则 server 生成会冲突

        # 生成 Server 证书
        ./easyrsa build-server-full server nopass 
        
        if [ ! -f "pki/issued/server.crt" ]; then
            echo "❌ 严重错误: Server 证书生成失败！"
            exit 1
        fi
        ./easyrsa gen-crl 
    fi

    # 4.4 生成 TLS Key
    if [ ! -f "${SERVER_DIR}/tc.key" ]; then
        openvpn --genkey secret "${SERVER_DIR}/tc.key"
    fi

    # 4.5 归档证书文件
    echo "--> 归档证书到配置目录..."
    cp "${PKI_DIR}/ca.crt" "${SERVER_DIR}/"
    cp "${PKI_DIR}/private/ca.key" "${SERVER_DIR}/"
    cp "${PKI_DIR}/issued/server.crt" "${SERVER_DIR}/"
    cp "${PKI_DIR}/private/server.key" "${SERVER_DIR}/"
    cp "${PKI_DIR}/crl.pem" "${SERVER_DIR}/"
    chmod 600 "${SERVER_DIR}/server.key" "${SERVER_DIR}/tc.key"

    # 4.6 生成 OpenVPN 配置文件 (server.conf)
    # 注意：使用 EC 算法时必须设置 dh none
    echo "--> 生成 server.conf..."
    cat > "${SERVER_DIR}/server.conf" <<EOF
port 1194
proto udp
dev tun
ca ${SERVER_DIR}/ca.crt
cert ${SERVER_DIR}/server.crt
key ${SERVER_DIR}/server.key
dh none
tls-auth ${SERVER_DIR}/tc.key 0
crl-verify ${SERVER_DIR}/crl.pem
topology subnet
server 10.8.0.0 255.255.255.0
push "redirect-gateway def1 bypass-dhcp"
push "dhcp-option DNS 8.8.8.8"
push "dhcp-option DNS 1.1.1.1"
keepalive 10 120
cipher AES-256-GCM
persist-key
persist-tun
status ${SERVER_DIR}/openvpn-status.log
log-append ${SERVER_DIR}/openvpn.log
verb 3
explicit-exit-notify 1
EOF
fi

# 5. 启动服务
# 清理旧进程 (防止容器重启时 PID 残留)
pkill -f openvpn 2>/dev/null
rm -f /run/openvpn/*.pid 2>/dev/null

echo ">>> 启动 OpenVPN 服务..."
# 以前台方式启动 OpenVPN 会导致脚本卡住，所以这里用 --daemon
openvpn --config "${SERVER_DIR}/server.conf" --daemon

echo ">>> 启动 Web 管理面板 (Go Backend)..."
# 切换回工作目录 (/app)
cd /app || cd "$DATA_DIR/.." || cd ../..

if [ -f "./vpn-server" ]; then
    # 使用 exec 替换当前 Shell 进程，让 Go 程序接收 Docker 的停止信号
    exec ./vpn-server
else
    echo "⚠️ 错误: 未找到 vpn-server 二进制文件。"
    echo "   如果是本地开发，请确保已执行: go build -o vpn-server cmd/server/main.go"
    exit 1
fi
