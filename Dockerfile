# === 第一阶段：编译构建 (Builder) ===
# 使用 alpine 标签自动获取最新稳定版 Go (1.23+)
FROM golang:alpine AS builder

WORKDIR /app

# 设置国内 GOPROXY，加速依赖下载
ENV GOPROXY=https://goproxy.cn,direct

# 安装 CGO 必须的依赖 (因为 go-sqlite3 需要 C 编译器)
RUN apk add --no-cache gcc musl-dev

# 1. 下载依赖 (利用 Docker 缓存层)
COPY go.mod go.sum ./
RUN go mod download

# 2. 复制代码
COPY . .

# [关键修复] 自动整理依赖关系，防止 go.mod 版本不一致报错
RUN go mod tidy

# 3. 编译二进制文件
# -ldflags="-s -w" 用于去除调试信息，减小二进制体积
RUN CGO_ENABLED=1 go build -ldflags="-s -w" -o vpn-server cmd/server/main.go

# === 第二阶段：运行时环境 (Runtime) ===
FROM alpine:latest

WORKDIR /app

# 安装运行时必要的工具
# openvpn: VPN服务
# easy-rsa: 证书工具
# iptables: NAT转发
# bash: 脚本依赖
# tzdata: 时区数据
RUN apk add --no-cache bash openvpn easy-rsa iptables tzdata

# 设置时区为上海
ENV TZ=Asia/Shanghai

# 从第一阶段复制编译好的程序
COPY --from=builder /app/vpn-server .

# 复制静态资源 (网页)
COPY web ./web

# 复制启动脚本和工具脚本
COPY docker-entrypoint.sh .
COPY scripts ./scripts

# 赋予脚本执行权限
RUN chmod +x docker-entrypoint.sh scripts/*.sh

# 设置环境变量默认值
ENV OPENVPN_DIR="/etc/openvpn"
ENV DB_PATH="/app/data.db"
ENV GIN_MODE=release

# 暴露端口
EXPOSE 8080 1194/udp

# 容器启动入口
ENTRYPOINT ["./docker-entrypoint.sh"]
