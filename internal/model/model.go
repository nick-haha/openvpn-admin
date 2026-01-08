package model

import (
	"time"
	"gorm.io/gorm"
)

// User 用户表
type User struct {
	gorm.Model
	Username   string    `gorm:"uniqueIndex;not null" json:"username"`
	Status     string    `gorm:"default:'active'" json:"status"`
	
	// 增强字段
	Note       string    `json:"note"`
	Department string    `json:"department"`
	Email      string    `json:"email"`
	
	// 有效期
	ExpiredAt  *time.Time `json:"expired_at"`

	// 流量统计 (持久化)
	TotalUp    int64     `gorm:"default:0" json:"total_up"`
	TotalDown  int64     `gorm:"default:0" json:"total_down"`
	
	// 实时状态 (不存库)
	IsOnline       bool   `gorm:"-" json:"is_online"`
	CurrentUp      int64  `gorm:"-" json:"current_up"`
	CurrentDown    int64  `gorm:"-" json:"current_down"`
	RealIP         string `gorm:"-" json:"real_ip"`
	ConnectedSince string `gorm:"-" json:"connected_since"`
}

// SystemConfig 系统配置
type SystemConfig struct {
	gorm.Model
	PublicIP    string `json:"public_ip"`
	PublicPort  string `json:"public_port"`
	Protocol    string `json:"protocol"`
	DNSServers  string `json:"dns_servers"`
	LocalRoutes string `json:"local_routes"`
	OrgName     string `json:"org_name"`
	LogoURL     string `json:"logo_url"`
}

// ShareLink 分享链接
type ShareLink struct {
	ID        string    `gorm:"primaryKey" json:"id"`
	Username  string    `gorm:"index" json:"username"`
	Type      string    `json:"type"`
	MaxOpens  int       `json:"max_opens"`
	Opens     int       `json:"opens"`
	ExpiresAt time.Time `json:"expires_at"`
	IsValid   bool      `gorm:"default:true" json:"is_valid"`
}

// AuditLog 审计日志 (之前缺失的部分)
type AuditLog struct {
	gorm.Model
	Operator  string `json:"operator"`
	Action    string `json:"action"`
	Details   string `json:"details"`
	IPAddress string `json:"ip"`
}

// Admin 管理员
type Admin struct {
	gorm.Model
	Username string `gorm:"uniqueIndex"`
	Password string
}
