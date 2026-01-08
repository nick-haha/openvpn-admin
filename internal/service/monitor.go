package service

import (
	"bufio"
	"log"
	"openvpn-admin/internal/model"
	"os"
	"strconv"
	"strings"
	"time"

	"gorm.io/gorm"
)

type TrafficMonitor struct {
	DB         *gorm.DB
	StatusFile string
	// 内存缓存：记录上一次读取到的流量值，用于计算增量
	// Key: Username (CN), Value: [Received, Sent]
	lastTraffic map[string][2]int64
}

func NewTrafficMonitor(db *gorm.DB) *TrafficMonitor {
	return &TrafficMonitor{
		DB:          db,
		StatusFile:  "/etc/openvpn/openvpn-status.log", // 必须与 server.conf 配置一致
		lastTraffic: make(map[string][2]int64),
	}
}

// Start 启动定时扫描
func (m *TrafficMonitor) Start() {
	ticker := time.NewTicker(10 * time.Second)
	go func() {
		for range ticker.C {
			m.syncTraffic()
		}
	}()
	log.Println("流量监控服务已启动 (每10秒扫描一次)")
}

func (m *TrafficMonitor) syncTraffic() {
	file, err := os.Open(m.StatusFile)
	if err != nil {
		// 文件可能还没生成（刚启动时），忽略错误
		return
	}
	defer file.Close()

	scanner := bufio.NewScanner(file)
	isClientSection := false
	
	// 本次扫描到的数据
	currentBatch := make(map[string][2]int64)

	for scanner.Scan() {
		line := scanner.Text()

		// 1. 定位到客户端列表部分
		if strings.HasPrefix(line, "Common Name,Real Address,Bytes Received") {
			isClientSection = true
			continue
		}
		if strings.HasPrefix(line, "ROUTING TABLE") {
			isClientSection = false
			break
		}

		// 2. 解析每一行: CommonName, RealAddress, BytesRecv, BytesSent, ConnectedSince
		if isClientSection {
			parts := strings.Split(line, ",")
			if len(parts) >= 5 {
				username := parts[0]
				// 忽略 UNDEF 用户
				if username == "UNDEF" {
					continue
				}

				bytesRecv, _ := strconv.ParseInt(parts[2], 10, 64)
				bytesSent, _ := strconv.ParseInt(parts[3], 10, 64)
				
				currentBatch[username] = [2]int64{bytesRecv, bytesSent}
			}
		}
	}

	// 3. 计算增量并更新 DB
	for username, traffic := range currentBatch {
		currRecv := traffic[0]
		currSent := traffic[1]

		last, exists := m.lastTraffic[username]
		var deltaRecv, deltaSent int64

		if !exists {
			// 如果是第一次发现这个用户在线，全部算作增量
			deltaRecv = currRecv
			deltaSent = currSent
		} else {
			// 如果 OpenVPN 重启了，当前值可能小于上一次值，这时候说明重置了
			if currRecv < last[0] {
				deltaRecv = currRecv
			} else {
				deltaRecv = currRecv - last[0]
			}

			if currSent < last[1] {
				deltaSent = currSent
			} else {
				deltaSent = currSent - last[1]
			}
		}

		// 更新内存缓存
		m.lastTraffic[username] = [2]int64{currRecv, currSent}

		// 如果有流量产生，更新数据库
		if deltaRecv > 0 || deltaSent > 0 {
			m.DB.Model(&model.User{}).Where("username = ?", username).Updates(map[string]interface{}{
				"bytes_received": gorm.Expr("bytes_received + ?", deltaRecv),
				"bytes_sent":     gorm.Expr("bytes_sent + ?", deltaSent),
				"last_seen":      time.Now(),
			})
		}
	}
}
