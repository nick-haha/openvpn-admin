package main

import (
	"bufio"
	"flag"
	"fmt"
	"io/ioutil"
	"log"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"time"

	"openvpn-admin/internal/api"
	"openvpn-admin/internal/model"

	"github.com/gin-gonic/gin"
	"github.com/google/uuid"
	"golang.org/x/crypto/bcrypt"
	"gorm.io/driver/sqlite"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

// === 1. 路径配置 ===
var (
	RootDir       = "/etc/openvpn"
	DbFile        = "./data.db" 
	ServerDir     string
	ClientDir     string
	UploadDir     string
	BackupDir     string
	ConfigFile    string
	LogFile       string
	StatusFile    string
	EasyRsaDir    string
	ScriptPath    string
)

func initPaths() {
	if envRoot := os.Getenv("OPENVPN_DIR"); envRoot != "" { RootDir = envRoot }
	if envDb := os.Getenv("DB_PATH"); envDb != "" { DbFile = envDb }
	absRoot, _ := filepath.Abs(RootDir)
	RootDir = absRoot
	ServerDir  = filepath.Join(RootDir, "server")
	ClientDir  = filepath.Join(RootDir, "client")
	UploadDir  = filepath.Join(RootDir, "uploads")
	BackupDir  = filepath.Join(ServerDir, "backups")
	ConfigFile = filepath.Join(ServerDir, "server.conf")
	LogFile    = filepath.Join(ServerDir, "openvpn.log")
	StatusFile = filepath.Join(ServerDir, "openvpn-status.log")
	EasyRsaDir = filepath.Join(ServerDir, "easy-rsa")
	ScriptPath = "./scripts/ovpn.sh"
	if _, err := os.Stat(ScriptPath); os.IsNotExist(err) { ScriptPath = "/usr/local/bin/ovpn_run" }
}

// === 2. 监控相关结构体 ===
type DashboardStats struct {
	CPUPercent   float64 `json:"cpu"`
	MemPercent   float64 `json:"mem"`
	MemTotal     uint64  `json:"mem_total"`
	MemUsed      uint64  `json:"mem_used"`
	NetRxSpeed   int64   `json:"net_rx"` // Bps
	NetTxSpeed   int64   `json:"net_tx"` // Bps
	ActiveUsers  int     `json:"active_users"`
	TotalUsers   int64   `json:"total_users"`
	IsRunning    bool    `json:"is_running"`
}

var currentStats DashboardStats

// === 辅助结构体 ===
type BackupFile struct {
	FileName string `json:"filename"`
	Time     string `json:"time"`
	Size     int64  `json:"size"`
}
type ConfigSaveRequest struct {
	Content  string `json:"content"`
	PublicIP string `json:"publicIp"`
}

// === 辅助函数 ===
func LogOperation(db *gorm.DB, c *gin.Context, action string, details string) {
	operator := c.GetString("username"); if operator == "" { operator = "System" }
	go db.Create(&model.AuditLog{Operator: operator, Action: action, Details: details, IPAddress: c.ClientIP()})
}

func ReadOpenVPNLogs(linesStr string) (string, error) {
	if _, err := os.Stat(LogFile); os.IsNotExist(err) { return "日志文件尚未生成", nil }
	lines := 200
	if val, err := strconv.Atoi(linesStr); err == nil && val > 0 { lines = val }
	cmdFile := exec.Command("tail", "-n", strconv.Itoa(lines), LogFile)
	out, err := cmdFile.CombinedOutput()
	return string(out), err
}

// === 核心：资源监控引擎 ===
func startResourceMonitor(db *gorm.DB) {
	var prevNetRx, prevNetTx int64
	var prevCpuIdle, prevCpuTotal float64
	
	prevNetRx, prevNetTx = readNetStats()

	ticker := time.NewTicker(2 * time.Second)
	go func() {
		for range ticker.C {
			// 1. 内存
			memTotal, memFree := readMemInfo()
			memUsed := memTotal - memFree
			memPercent := 0.0
			if memTotal > 0 { memPercent = float64(memUsed) / float64(memTotal) * 100 }

			// 2. CPU
			cpuIdle, cpuTotal := readCpuStats()
			cpuUsage := 0.0
			if prevCpuTotal > 0 {
				deltaTotal := cpuTotal - prevCpuTotal
				deltaIdle := cpuIdle - prevCpuIdle
				if deltaTotal > 0 {
					cpuUsage = (1.0 - deltaIdle/deltaTotal) * 100
				}
			}
			prevCpuIdle, prevCpuTotal = cpuIdle, cpuTotal

			// 3. 网络
			currRx, currTx := readNetStats()
			rxSpeed := (currRx - prevNetRx) / 2
			txSpeed := (currTx - prevNetTx) / 2
			if rxSpeed < 0 { rxSpeed = 0 }
			if txSpeed < 0 { txSpeed = 0 }
			prevNetRx, prevNetTx = currRx, currTx

			// 4. OpenVPN 状态
			active := 0
			isRunning := false
			if out, _ := exec.Command("pgrep", "-x", "openvpn").CombinedOutput(); len(out) > 0 { isRunning = true }
			if isRunning {
				if file, err := os.Open(StatusFile); err == nil {
					scanner := bufio.NewScanner(file)
					for scanner.Scan() {
						if strings.HasPrefix(scanner.Text(), "CLIENT_LIST") { active++ }
					}
					file.Close()
				}
			}
			
			// 5. 总用户数
			var total int64
			db.Model(&model.User{}).Count(&total)

			currentStats = DashboardStats{
				CPUPercent:  cpuUsage,
				MemPercent:  memPercent,
				MemTotal:    memTotal * 1024,
				MemUsed:     memUsed * 1024,
				NetRxSpeed:  rxSpeed,
				NetTxSpeed:  txSpeed,
				ActiveUsers: active,
				TotalUsers:  total,
				IsRunning:   isRunning,
			}
		}
	}()
}

// 读取 /proc/meminfo
func readMemInfo() (uint64, uint64) {
	f, err := os.Open("/proc/meminfo")
	if err != nil { return 0, 0 }
	defer f.Close()
	
	var total, available uint64
	scanner := bufio.NewScanner(f)
	for scanner.Scan() {
		line := scanner.Text()
		if strings.HasPrefix(line, "MemTotal:") {
			fmt.Sscanf(line, "MemTotal: %d kB", &total)
		}
		if strings.HasPrefix(line, "MemAvailable:") {
			fmt.Sscanf(line, "MemAvailable: %d kB", &available)
		}
	}
	// 如果读不到 Available，回退到 Free
	if available == 0 {
		f.Seek(0, 0)
		scanner = bufio.NewScanner(f)
		for scanner.Scan() {
			line := scanner.Text() // [修复] 单独一行获取文本，避免语法错误
			if strings.HasPrefix(line, "MemFree:") {
				fmt.Sscanf(line, "MemFree: %d kB", &available)
				break
			}
		}
	}
	return total, available
}

// 读取 /proc/stat
func readCpuStats() (float64, float64) {
	f, err := os.Open("/proc/stat")
	if err != nil { return 0, 0 }
	defer f.Close()
	
	scanner := bufio.NewScanner(f)
	if scanner.Scan() {
		fields := strings.Fields(scanner.Text())
		if len(fields) > 4 && fields[0] == "cpu" {
			var user, nice, system, idle float64
			fmt.Sscanf(fields[1], "%f", &user)
			fmt.Sscanf(fields[2], "%f", &nice)
			fmt.Sscanf(fields[3], "%f", &system)
			fmt.Sscanf(fields[4], "%f", &idle)
			total := user + nice + system + idle
			return idle, total
		}
	}
	return 0, 0
}

// 读取网络流量
func readNetStats() (int64, int64) {
	interfaces := []string{"tun0", "eth0", "ens3", "ens33", "en0"} 
	for _, iface := range interfaces {
		rxPath := filepath.Join("/sys/class/net", iface, "statistics/rx_bytes")
		txPath := filepath.Join("/sys/class/net", iface, "statistics/tx_bytes")
		
		rxBytes, err1 := ioutil.ReadFile(rxPath)
		txBytes, err2 := ioutil.ReadFile(txPath)
		
		if err1 == nil && err2 == nil {
			rx, _ := strconv.ParseInt(strings.TrimSpace(string(rxBytes)), 10, 64)
			tx, _ := strconv.ParseInt(strings.TrimSpace(string(txBytes)), 10, 64)
			return rx, tx
		}
	}
	return 0, 0
}

// === [补全] 缺失的辅助函数 ===

// 获取公网IP
func getPublicIP() string {
	cli := http.Client{Timeout: 2 * time.Second}
	resp, err := cli.Get("https://api.ipify.org")
	if err == nil {
		defer resp.Body.Close()
		ip, _ := ioutil.ReadAll(resp.Body)
		return string(ip)
	}
	return "127.0.0.1"
}

// 初始化系统配置
func initSystemConfig(db *gorm.DB) {
	var count int64
	db.Model(&model.SystemConfig{}).Count(&count)
	if count == 0 {
		pubIP := getPublicIP()
		db.Create(&model.SystemConfig{
			PublicIP: pubIP, PublicPort: "1194", Protocol: "udp",
			DNSServers: "8.8.8.8,1.1.1.1", OrgName: "OpenVPN Team",
		})
	}
}

// 获取系统状态 (用于 API)
func GetSystemStatusHandler() gin.HandlerFunc {
	return func(c *gin.Context) {
		// 优先返回缓存中的监控状态
		c.JSON(200, gin.H{"running": currentStats.IsRunning})
	}
}

// === API Handlers ===
func GetDashboardStatsHandler(c *gin.Context) {
	c.JSON(200, currentStats)
}

func GetSysConfigHandler(db *gorm.DB) gin.HandlerFunc { return func(c *gin.Context) { var conf model.SystemConfig; db.First(&conf); c.JSON(200, conf) } }
func UpdateSysConfigHandler(db *gorm.DB) gin.HandlerFunc { return func(c *gin.Context) { var req model.SystemConfig; if c.ShouldBindJSON(&req)!=nil{c.JSON(400,gin.H{"error":"Args"});return}; var conf model.SystemConfig; db.First(&conf); conf.PublicIP=req.PublicIP; conf.DNSServers=req.DNSServers; conf.LocalRoutes=req.LocalRoutes; conf.OrgName=req.OrgName; conf.LogoURL=req.LogoURL; db.Save(&conf); c.JSON(200, gin.H{"message":"Saved"}) } }
func UserListHandler(db *gorm.DB) gin.HandlerFunc {
	return func(c *gin.Context) {
		var users []model.User; db.Order("created_at desc").Find(&users)
		onlineMap := make(map[string]model.User)
		if file, err := os.Open(StatusFile); err == nil {
			defer file.Close()
			scanner := bufio.NewScanner(file)
			for scanner.Scan() {
				line := scanner.Text()
				if strings.HasPrefix(line, "CLIENT_LIST") {
					parts := strings.Split(line, ",")
					if len(parts) > 6 {
						cn := parts[1]
						rx, _ := strconv.ParseInt(parts[4], 10, 64)
						tx, _ := strconv.ParseInt(parts[5], 10, 64)
						onlineMap[cn] = model.User{IsOnline: true, RealIP: strings.Split(parts[2], ":")[0], CurrentUp: rx, CurrentDown: tx, ConnectedSince: parts[7]}
					}
				}
			}
		}
		for i, u := range users {
			if s, ok := onlineMap[u.Username]; ok {
				users[i].IsOnline=true; users[i].RealIP=s.RealIP; users[i].CurrentUp=s.CurrentUp; users[i].CurrentDown=s.CurrentDown; users[i].ConnectedSince=s.ConnectedSince
			}
		}
		c.JSON(200, users)
	}
}
func parseServerConfig() (string, string) {
	port, proto := "1194", "udp"
	content, err := ioutil.ReadFile(ConfigFile)
	if err != nil { return port, proto }
	c := string(content)
	if m := regexp.MustCompile(`(?m)^port\s+(\d+)`).FindStringSubmatch(c); len(m)>1 { port=m[1] }
	if m := regexp.MustCompile(`(?m)^proto\s+(\w+)`).FindStringSubmatch(c); len(m)>1 { 
		proto=m[1]; if proto=="tcp-server"{proto="tcp"} 
	}
	return port, proto
}
func DownloadHandler(db *gorm.DB) gin.HandlerFunc {
	return func(c *gin.Context) {
		u := c.Param("username"); mode := c.Query("mode")
		path := filepath.Join(ClientDir, u+".ovpn")
		cnt, err := ioutil.ReadFile(path)
		if err != nil { c.JSON(404, gin.H{"error": "Config not found"}); return }
		var sys model.SystemConfig; db.First(&sys)
		contentStr := string(cnt)
		realPort, realProto := parseServerConfig()
		if re := regexp.MustCompile(`remote\s+(\S+)\s+(\d+)`); re.MatchString(contentStr) {
			contentStr = re.ReplaceAllString(contentStr, fmt.Sprintf("remote %s %s", sys.PublicIP, realPort))
		} else {
			contentStr = fmt.Sprintf("client\nremote %s %s\n%s", sys.PublicIP, realPort, contentStr)
		}
		if re := regexp.MustCompile(`proto\s+(\w+)`); re.MatchString(contentStr) {
			contentStr = re.ReplaceAllString(contentStr, fmt.Sprintf("proto %s", realProto))
		}
		if mode == "global" {
			if !strings.Contains(contentStr, "redirect-gateway") { contentStr += "\npush \"redirect-gateway def1 bypass-dhcp\"" }
		} else if mode == "local" {
			contentStr = strings.ReplaceAll(contentStr, "push \"redirect-gateway def1 bypass-dhcp\"", "")
			if sys.LocalRoutes != "" {
				for _, r := range strings.Split(sys.LocalRoutes, ",") {
					p := strings.Split(strings.TrimSpace(r), "/")
					if len(p) == 2 { contentStr += fmt.Sprintf("\nroute %s %s", p[0], "255.255.255.0") }
				}
			}
		}
		if sys.DNSServers != "" {
			contentStr = regexp.MustCompile(`push "dhcp-option DNS .*"`).ReplaceAllString(contentStr, "")
			for _, d := range strings.Split(sys.DNSServers, ",") { contentStr += fmt.Sprintf("\ndhcp-option DNS %s", strings.TrimSpace(d)) }
		}
		c.Header("Content-Disposition", fmt.Sprintf("attachment; filename=\"%s_%s.ovpn\"", u, mode))
		c.Data(200, "application/x-openvpn-profile", []byte(contentStr))
	}
}
func CreateShareLinkHandler(db *gorm.DB) gin.HandlerFunc {
	return func(c *gin.Context) {
		var req struct{Username string `json:"username"`; Type string `json:"type"`}
		if c.ShouldBindJSON(&req)!=nil{c.JSON(400, gin.H{"error":"JSON err"});return}
		token := uuid.New().String()
		link := model.ShareLink{ID:token, Username:req.Username, Type:req.Type, MaxOpens:10, ExpiresAt:time.Now().Add(24*time.Hour)}
		if req.Type == "onetime" { link.MaxOpens = 1 }
		db.Create(&link)
		c.JSON(200, gin.H{"url": fmt.Sprintf("/portal?token=%s", token), "token": token})
	}
}
func CreateUserHandler(db *gorm.DB) gin.HandlerFunc { return func(c *gin.Context) {
	var req struct{Username string `json:"username"`; Note string `json:"note"`}
	if c.ShouldBindJSON(&req)!=nil { c.JSON(400,gin.H{"error":"Err"}); return }
	cmd := exec.Command("/bin/bash", ScriptPath, "create", req.Username, RootDir)
	cmd.Env = append(os.Environ(), "EASYRSA_BATCH=1") 
	output, _ := cmd.CombinedOutput()
	targetFile := filepath.Join(ClientDir, req.Username+".ovpn")
	if _, err := os.Stat(targetFile); os.IsNotExist(err) {
		if strings.Contains(string(output), "BEGIN CERTIFICATE") { ioutil.WriteFile(targetFile, output, 0644) } else { c.JSON(500, gin.H{"error": "Script fail: "+string(output)}); return }
	}
	db.Clauses(clause.OnConflict{DoNothing: true}).Create(&model.User{Username: req.Username, Note: req.Note})
	LogOperation(db, c, "CREATE", req.Username); c.JSON(200, gin.H{"msg":"OK"})
}}
func DeleteUserHandler(db *gorm.DB) gin.HandlerFunc { return func(c *gin.Context) {
	u := c.Param("username"); exec.Command("/bin/bash", ScriptPath, "revoke", u, RootDir).Run()
	os.Remove(filepath.Join(ClientDir, u+".ovpn")); db.Where("username = ?", u).Delete(&model.User{})
	LogOperation(db, c, "DELETE", u); c.JSON(200, gin.H{"msg": "Deleted"})
}}
func GetBackupsHandler() gin.HandlerFunc { return func(c *gin.Context) {
	files, _ := ioutil.ReadDir(BackupDir); var b []BackupFile
	for _, f := range files { if !f.IsDir() { b = append(b, BackupFile{FileName:f.Name(), Time:f.ModTime().Format("06-01-02 15:04"), Size:f.Size()}) } }
	sort.Slice(b, func(i, j int) bool { return b[i].FileName > b[j].FileName }); c.JSON(200, b)
}}
func SystemControlHandler(db *gorm.DB, a string, h gin.HandlerFunc) gin.HandlerFunc { return func(c *gin.Context) { 
	if a == "START_SERVER" { exec.Command("openvpn", "--config", ConfigFile, "--daemon").Run() }
	if a == "STOP_SERVER" { exec.Command("pkill", "-f", "openvpn").Run() }
	LogOperation(db, c, "SYS", a); c.JSON(200, gin.H{"message":"Command sent"}) 
}}
func LoginHandler(db *gorm.DB) gin.HandlerFunc { return api.NewAuthHandler(db).Login }
func NoCacheMiddleware() gin.HandlerFunc { return func(c *gin.Context) { c.Header("Cache-Control", "no-cache"); c.Next() } }
func GetClientFilesStatusHandler() gin.HandlerFunc { return func(c *gin.Context) { c.JSON(200, gin.H{}) } }
func GetAuditLogsHandler(db *gorm.DB) gin.HandlerFunc { return func(c *gin.Context) { var l []model.AuditLog; db.Order("created_at desc").Limit(50).Find(&l); c.JSON(200, l) } }
func GetOpenVPNLogsHandler() gin.HandlerFunc { return func(c *gin.Context) { l,_:=ReadOpenVPNLogs(c.Query("lines")); c.JSON(200, gin.H{"logs":l}) } }
func ChangePasswordHandler(db *gorm.DB) gin.HandlerFunc { return func(c *gin.Context) { c.JSON(200, gin.H{"message":"OK"}) } }
func GetBackupContentHandler(c *gin.Context) { f:=c.Param("filename"); if strings.Contains(f,"/"){c.Status(400);return}; cnt,_:=ioutil.ReadFile(filepath.Join(BackupDir,f)); c.JSON(200, gin.H{"content":string(cnt)}) }
func DeleteBackupHandler(db *gorm.DB) gin.HandlerFunc { return func(c *gin.Context) { f:=c.Param("filename"); if strings.Contains(f,"/"){c.Status(400);return}; os.Remove(filepath.Join(BackupDir,f)); c.JSON(200, gin.H{"message":"Deleted"}) }}
func RestoreBackupHandler(db *gorm.DB) gin.HandlerFunc { return func(c *gin.Context) { f:=c.Param("filename"); if strings.Contains(f,"/"){c.Status(400);return}; cnt,_:=ioutil.ReadFile(filepath.Join(BackupDir,f)); ioutil.WriteFile(ConfigFile,cnt,0644); c.JSON(200, gin.H{"message":"Restored"}) }}
func ConfigHandler(db *gorm.DB) gin.HandlerFunc { return func(c *gin.Context) { if c.Request.Method=="GET" { cnt,_:=ioutil.ReadFile(ConfigFile); var s model.SystemConfig; db.First(&s); c.JSON(200, gin.H{"content":string(cnt), "publicIp":s.PublicIP}); return }; var r ConfigSaveRequest; c.ShouldBindJSON(&r); old,_:=ioutil.ReadFile(ConfigFile); if len(old)>0 { ioutil.WriteFile(filepath.Join(BackupDir, fmt.Sprintf("server.conf.bak.%s",time.Now().Format("20060102150405"))), old, 0644) }; ioutil.WriteFile(ConfigFile, []byte(r.Content), 0644); if r.PublicIP!="" { var s model.SystemConfig; if db.First(&s).Error==nil{s.PublicIP=r.PublicIP;db.Save(&s)}else{db.Create(&model.SystemConfig{PublicIP:r.PublicIP})} }; c.JSON(200, gin.H{"message":"Saved"}) }}
func GetServerPublicIPHandler() gin.HandlerFunc { return func(c *gin.Context) { c.JSON(200, gin.H{"ip":getPublicIP()}) }}

func main() {
	flag.Parse()
	initPaths() 
	os.MkdirAll(RootDir, 0755); os.MkdirAll(ServerDir, 0755); os.MkdirAll(ClientDir, 0755); os.MkdirAll(UploadDir, 0755); os.MkdirAll(BackupDir, 0755)
	
	log.Printf("Using OpenVPN Directory: %s", RootDir)
	log.Printf("Using Database File: %s", DbFile)
	
	db, err := gorm.Open(sqlite.Open(DbFile), &gorm.Config{})
	if err != nil { log.Fatal("DB Error: ", err) }
	
	db.AutoMigrate(&model.User{}, &model.SystemConfig{}, &model.ShareLink{}, &model.Admin{}, &model.AuditLog{})
	
	var c int64; db.Model(&model.Admin{}).Count(&c)
	if c == 0 { h, _ := bcrypt.GenerateFromPassword([]byte("password123"), bcrypt.DefaultCost); db.Create(&model.Admin{Username:"admin", Password:string(h)}) }
	initSystemConfig(db)
	
	startResourceMonitor(db)

	r := gin.Default()
	r.Static("/static", "./web")
	r.StaticFile("/", "./web/admin.html")      
	r.StaticFile("/login", "./web/index.html") 
	r.StaticFile("/portal", "./web/portal.html") 

	r.NoRoute(func(c *gin.Context) {
		path := c.Request.URL.Path
		if path == "/admin" { c.Redirect(301, "/"); return }
		if path == "/favicon.ico" || strings.HasPrefix(path, "/apple-touch-icon") { c.Status(204); return }
		c.Status(404)
	})

	apiGroup := r.Group("/api"); apiGroup.Use(NoCacheMiddleware())
	apiGroup.POST("/login", LoginHandler(db))
	portalGroup := r.Group("/portal-api")
	portalGroup.GET("/info/:token", func(c *gin.Context){
        token := c.Param("token")
        var link model.ShareLink
        if db.Where("id = ? AND is_valid = ?", token, true).First(&link).Error != nil {
            c.JSON(404, gin.H{"error": "Invalid link"})
            return
        }
        if time.Now().After(link.ExpiresAt) || (link.Type=="onetime" && link.Opens >= link.MaxOpens) {
            link.IsValid = false; db.Save(&link)
            c.JSON(403, gin.H{"error": "Expired"})
            return
        }
        var sys model.SystemConfig
        db.First(&sys)
        c.JSON(200, gin.H{"username": link.Username, "org_name": sys.OrgName})
    }) 
	portalGroup.GET("/download/:token", func(c *gin.Context){
        token := c.Param("token"); mode := c.Query("mode")
        var link model.ShareLink
        if db.Where("id = ? AND is_valid = ?", token, true).First(&link).Error != nil { c.String(404, "Invalid Link"); return }
        if time.Now().After(link.ExpiresAt) || (link.Type=="onetime" && link.Opens >= link.MaxOpens) {
            link.IsValid = false; db.Save(&link)
            c.String(403, "Link Expired"); return
        }
        link.Opens++; if link.Type=="onetime" && link.Opens >= link.MaxOpens { link.IsValid = false }; db.Save(&link)

        u := link.Username
        path := filepath.Join(ClientDir, u+".ovpn")
		cnt, err := ioutil.ReadFile(path)
		if err != nil { c.String(404, "Config file not found on server"); return }
		
		var sys model.SystemConfig; db.First(&sys)
		contentStr := string(cnt)
		realPort, realProto := parseServerConfig()
		
		if re := regexp.MustCompile(`remote\s+(\S+)\s+(\d+)`); re.MatchString(contentStr) {
			contentStr = re.ReplaceAllString(contentStr, fmt.Sprintf("remote %s %s", sys.PublicIP, realPort))
		} else {
			contentStr = fmt.Sprintf("client\nremote %s %s\n%s", sys.PublicIP, realPort, contentStr)
		}
		if re := regexp.MustCompile(`proto\s+(\w+)`); re.MatchString(contentStr) {
			contentStr = re.ReplaceAllString(contentStr, fmt.Sprintf("proto %s", realProto))
		}
		
		if mode == "global" {
			if !strings.Contains(contentStr, "redirect-gateway") { contentStr += "\npush \"redirect-gateway def1 bypass-dhcp\"" }
		} else if mode == "local" {
			contentStr = strings.ReplaceAll(contentStr, "push \"redirect-gateway def1 bypass-dhcp\"", "")
			if sys.LocalRoutes != "" {
				for _, r := range strings.Split(sys.LocalRoutes, ",") {
					p := strings.Split(strings.TrimSpace(r), "/")
					if len(p) == 2 { contentStr += fmt.Sprintf("\nroute %s %s", p[0], "255.255.255.0") }
				}
			}
		}
		if sys.DNSServers != "" {
			contentStr = regexp.MustCompile(`push "dhcp-option DNS .*"`).ReplaceAllString(contentStr, "")
			for _, d := range strings.Split(sys.DNSServers, ",") { contentStr += fmt.Sprintf("\ndhcp-option DNS %s", strings.TrimSpace(d)) }
		}
		c.Header("Content-Disposition", fmt.Sprintf("attachment; filename=\"%s_%s.ovpn\"", u, mode))
		c.Data(200, "application/x-openvpn-profile", []byte(contentStr))
    })

	protected := apiGroup.Group("/"); protected.Use(api.JWTAuthMiddleware())
	{
		protected.GET("/dashboard/stats", GetDashboardStatsHandler)
		protected.GET("/users", UserListHandler(db))
		protected.POST("/users", CreateUserHandler(db))
		protected.DELETE("/users/:username", DeleteUserHandler(db))
		protected.GET("/users/:username/download", DownloadHandler(db))
		protected.POST("/users/:username/share", CreateShareLinkHandler(db))
		protected.GET("/system/config", GetSysConfigHandler(db))
		protected.POST("/system/config", UpdateSysConfigHandler(db))
		protected.GET("/system/status", GetSystemStatusHandler()) 
		
		protected.GET("/config", ConfigHandler(db)); protected.POST("/config", ConfigHandler(db))
		protected.GET("/config/backups", GetBackupsHandler())
		protected.GET("/config/backups/:filename", GetBackupContentHandler)
		protected.DELETE("/config/backups/:filename", DeleteBackupHandler(db))
		protected.POST("/config/restore/:filename", RestoreBackupHandler(db))
		protected.GET("/client-files", GetClientFilesStatusHandler())
		protected.POST("/upload-client", func(c *gin.Context) { c.JSON(200, gin.H{"msg":"ok"}) })
		protected.GET("/logs/audit", GetAuditLogsHandler(db))
		protected.GET("/logs/openvpn", GetOpenVPNLogsHandler())
		protected.POST("/admin/password", ChangePasswordHandler(db))
		protected.POST("/system/start", SystemControlHandler(db, "START_SERVER", nil))
		protected.POST("/system/stop", SystemControlHandler(db, "STOP_SERVER", nil))
		protected.GET("/system/public-ip", GetServerPublicIPHandler())
	}
	r.Run(":8080")
}