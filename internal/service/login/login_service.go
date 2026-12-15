package login

import (
	"bufio"
	"crypto/pbkdf2"
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"dst-admin-go/internal/config"
	"dst-admin-go/internal/model"
	"dst-admin-go/internal/pkg/response"
	"encoding/base64"
	"errors"
	"fmt"
	"log"
	"net"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"

	"github.com/gin-contrib/sessions"

	"github.com/gin-gonic/gin"
	"gorm.io/gorm"
)

const (
	passwordHashPrefix = "pbkdf2-sha256$"
	pbkdf2Iterations   = 120000
	pbkdf2KeyLength    = 32
	pbkdf2SaltLength   = 16
)

var (
	ErrAlreadyInitialized = errors.New("系统已初始化")
	ErrInvalidInput       = errors.New("参数无效")
)

type LoginService struct {
	config *config.Config
	db     *gorm.DB
	initMu sync.Mutex
}

// passwordPath 账户信息文件的完整路径，与 dst_config 共用同一个数据目录
func (l *LoginService) passwordPath() string {
	return filepath.Join(l.config.DataDir, "password.txt")
}

// FirstInitMarkerPath 首次初始化标记文件的完整路径
func (l *LoginService) FirstInitMarkerPath() string {
	return filepath.Join(l.config.DataDir, "first")
}

type UserInfo struct {
	Username    string `json:"username"`
	Password    string `json:"password"`
	DisplayName string `json:"displayName"`
	PhotoURL    string `json:"photoURL"`
}

func NewLoginService(config *config.Config, db ...*gorm.DB) *LoginService {
	svc := &LoginService{
		config: config,
	}
	if len(db) > 0 {
		svc.db = db[0]
	}
	return svc
}

// IsInitialized reports whether the first-run initialization completed,
// checking the legacy marker file as a fallback.
func (l *LoginService) IsInitialized() (bool, error) {
	if l.db != nil {
		var kv model.KV
		err := l.db.Where("key = ?", "FIRST_INIT").First(&kv).Error
		if err == nil && kv.Value == "TRUE" {
			return true, nil
		}
		if err != nil && !errors.Is(err, gorm.ErrRecordNotFound) {
			return false, err
		}
	}
	if _, err := os.Stat(l.FirstInitMarkerPath()); err == nil {
		return true, nil
	} else if !os.IsNotExist(err) {
		return false, err
	}
	return false, nil
}

// InitFirst creates the initial account once and records the FIRST_INIT marker
// in the database. Concurrent calls are serialized and re-check state.
func (l *LoginService) InitFirst(userInfo UserInfo) error {
	l.initMu.Lock()
	defer l.initMu.Unlock()

	initialized, err := l.IsInitialized()
	if err != nil {
		return err
	}
	if initialized {
		return ErrAlreadyInitialized
	}
	if strings.TrimSpace(userInfo.Username) == "" || userInfo.Password == "" {
		return fmt.Errorf("%w: username 和 password 不能为空", ErrInvalidInput)
	}
	if err := validateUserForWrite(userInfo); err != nil {
		return fmt.Errorf("%w: %v", ErrInvalidInput, err)
	}
	if l.db == nil {
		if err := l.InitUserInfo(userInfo); err != nil {
			return err
		}
		return os.WriteFile(l.FirstInitMarkerPath(), []byte("TRUE"), 0600)
	}
	return l.db.Transaction(func(tx *gorm.DB) error {
		var count int64
		if err := tx.Model(&model.KV{}).Where("key = ?", "FIRST_INIT").Count(&count).Error; err != nil {
			return err
		}
		if count > 0 {
			return ErrAlreadyInitialized
		}
		if err := tx.Create(&model.KV{Key: "FIRST_INIT", Value: "TRUE"}).Error; err != nil {
			return err
		}
		return l.InitUserInfo(userInfo)
	})
}

func (l *LoginService) readUser() (UserInfo, error) {
	file, err := os.Open(l.passwordPath())
	if err != nil {
		return UserInfo{}, err
	}
	defer file.Close()

	user := UserInfo{}
	scanner := bufio.NewScanner(file)
	for scanner.Scan() {
		line := strings.TrimSpace(scanner.Text())
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		key, value, ok := strings.Cut(line, "=")
		if !ok {
			continue
		}
		key = strings.ToLower(strings.TrimSpace(key))
		value = strings.TrimSpace(value)
		switch key {
		case "username":
			user.Username = value
		case "password":
			user.Password = value
		case "displayname":
			user.DisplayName = value
		case "photourl":
			user.PhotoURL = value
		}
	}
	if err := scanner.Err(); err != nil {
		return UserInfo{}, err
	}
	if user.Username == "" {
		return UserInfo{}, errors.New("账户文件缺少 username")
	}
	return user, nil
}

func validateUserForWrite(user UserInfo) error {
	if strings.TrimSpace(user.Username) == "" {
		return errors.New("username 不能为空")
	}
	if strings.ContainsAny(user.Username+user.DisplayName+user.PhotoURL, "\r\n\x00") {
		return errors.New("账户信息包含非法字符")
	}
	return nil
}

func (l *LoginService) writeUser(user UserInfo) error {
	if err := validateUserForWrite(user); err != nil {
		return err
	}
	if err := os.MkdirAll(l.config.DataDir, 0755); err != nil {
		return err
	}
	tmp, err := os.CreateTemp(l.config.DataDir, ".password-*.tmp")
	if err != nil {
		return err
	}
	tmpName := tmp.Name()
	defer os.Remove(tmpName)

	if err := tmp.Chmod(0600); err != nil {
		tmp.Close()
		return err
	}
	lines := []string{
		"username = " + user.Username,
		"password = " + user.Password,
		"displayName = " + user.DisplayName,
		"photoURL = " + user.PhotoURL,
	}
	for _, line := range lines {
		if _, err := fmt.Fprintln(tmp, line); err != nil {
			tmp.Close()
			return err
		}
	}
	if err := tmp.Sync(); err != nil {
		tmp.Close()
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	return os.Rename(tmpName, l.passwordPath())
}

func hashPassword(password string) (string, error) {
	if password == "" {
		return "", errors.New("密码不能为空")
	}
	salt := make([]byte, pbkdf2SaltLength)
	if _, err := rand.Read(salt); err != nil {
		return "", err
	}
	key, err := pbkdf2.Key(sha256.New, password, salt, pbkdf2Iterations, pbkdf2KeyLength)
	if err != nil {
		return "", err
	}
	return passwordHashPrefix + strconv.Itoa(pbkdf2Iterations) + "$" +
		base64.RawStdEncoding.EncodeToString(salt) + "$" +
		base64.RawStdEncoding.EncodeToString(key), nil
}

func isHashedPassword(stored string) bool {
	return strings.HasPrefix(stored, passwordHashPrefix)
}

func verifyPassword(stored, password string) (ok bool, legacy bool, err error) {
	if isHashedPassword(stored) {
		parts := strings.Split(stored, "$")
		if len(parts) != 4 {
			return false, false, errors.New("密码哈希格式错误")
		}
		iterations, err := strconv.Atoi(parts[1])
		if err != nil || iterations <= 0 || iterations > 10000000 {
			return false, false, errors.New("密码哈希参数错误")
		}
		salt, err := base64.RawStdEncoding.DecodeString(parts[2])
		if err != nil {
			return false, false, err
		}
		expected, err := base64.RawStdEncoding.DecodeString(parts[3])
		if err != nil {
			return false, false, err
		}
		actual, err := pbkdf2.Key(sha256.New, password, salt, iterations, len(expected))
		if err != nil {
			return false, false, err
		}
		return subtle.ConstantTimeCompare(actual, expected) == 1, false, nil
	}
	return subtle.ConstantTimeCompare([]byte(stored), []byte(password)) == 1, true, nil
}

// GetUserInfo 返回给前端的用户信息，不包含密码哈希
func (l *LoginService) GetUserInfo() (UserInfo, error) {
	user, err := l.readUser()
	if err != nil {
		return UserInfo{}, err
	}
	user.Password = ""
	return user, nil
}

func (l *LoginService) Login(userInfo UserInfo, ctx *gin.Context) *response.Response {
	res := &response.Response{}
	user, err := l.readUser()
	if err != nil {
		res.Code = 500
		res.Msg = "读取账户信息失败"
		log.Println("读取账户信息失败:", err)
		return res
	}

	if !l.IsWhiteIP(ctx) {
		ok, legacy, verifyErr := verifyPassword(user.Password, userInfo.Password)
		if verifyErr != nil {
			log.Println("校验密码失败:", verifyErr)
			ok = false
		}
		if userInfo.Username != user.Username || !ok {
			res.Code = 401
			res.Msg = "用户名或密码错误"
			return res
		}
		if legacy {
			hashed, hashErr := hashPassword(userInfo.Password)
			if hashErr == nil {
				user.Password = hashed
				if writeErr := l.writeUser(user); writeErr != nil {
					log.Println("升级密码哈希失败:", writeErr)
				}
			}
		}
	}

	session := sessions.Default(ctx)
	session.Set("username", user.Username)
	if err := session.Save(); err != nil {
		log.Println("保存会话失败:", err)
		res.Code = 500
		res.Msg = "登录会话保存失败"
		return res
	}

	res.Code = 200
	res.Msg = "Login success"
	res.Data = map[string]interface{}{
		"username":    user.Username,
		"displayName": user.DisplayName,
		"photoURL":    user.PhotoURL,
	}
	return res
}

func (l *LoginService) Logout(ctx *gin.Context) {
	session := sessions.Default(ctx)
	session.Clear()
	if err := session.Save(); err != nil {
		log.Println("注销会话失败:", err)
	}
}

func (l *LoginService) DirectLogin(ctx *gin.Context) {
	user, err := l.readUser()
	if err != nil {
		log.Println("读取账户信息失败:", err)
		return
	}
	session := sessions.Default(ctx)
	session.Set("username", user.Username)
	if err := session.Save(); err != nil {
		log.Println("保存会话失败:", err)
	}
}

func (l *LoginService) ChangeUser(username, password string) {
	user, err := l.readUser()
	if err != nil {
		log.Println("读取账户信息失败:", err)
		return
	}
	user.Username = username
	if password != "" {
		hashed, hashErr := hashPassword(password)
		if hashErr != nil {
			log.Println("生成密码哈希失败:", hashErr)
			return
		}
		user.Password = hashed
	}
	if err := l.writeUser(user); err != nil {
		log.Println("修改账户失败:", err)
	}
}

func (l *LoginService) ChangePassword(newPassword string) *response.Response {
	res := &response.Response{}
	if strings.TrimSpace(newPassword) == "" {
		res.Code = 400
		res.Msg = "新密码不能为空"
		return res
	}
	user, err := l.readUser()
	if err != nil {
		res.Code = 500
		res.Msg = "读取账户信息失败"
		return res
	}
	hashed, err := hashPassword(newPassword)
	if err != nil {
		res.Code = 500
		res.Msg = "生成密码哈希失败"
		return res
	}
	user.Password = hashed
	if err := l.writeUser(user); err != nil {
		res.Code = 500
		res.Msg = "保存密码失败"
		return res
	}
	res.Code = 200
	res.Msg = "Update user new password success"
	return res
}

func (l *LoginService) InitUserInfo(userInfo UserInfo) error {
	if strings.TrimSpace(userInfo.Username) == "" {
		return errors.New("username 不能为空")
	}
	if userInfo.Password == "" {
		return errors.New("password 不能为空")
	}
	hashed, err := hashPassword(userInfo.Password)
	if err != nil {
		return err
	}
	userInfo.Password = hashed
	return l.writeUser(userInfo)
}

// UpdateUserInfo 更新用户名/显示信息；密码为空时保留现有密码哈希
func (l *LoginService) UpdateUserInfo(userInfo UserInfo) error {
	user, err := l.readUser()
	if err != nil {
		return err
	}
	if strings.TrimSpace(userInfo.Username) != "" {
		user.Username = strings.TrimSpace(userInfo.Username)
	}
	if userInfo.DisplayName != "" {
		user.DisplayName = userInfo.DisplayName
	}
	if userInfo.PhotoURL != "" {
		user.PhotoURL = userInfo.PhotoURL
	}
	if userInfo.Password != "" {
		hashed, hashErr := hashPassword(userInfo.Password)
		if hashErr != nil {
			return hashErr
		}
		user.Password = hashed
	}
	return l.writeUser(user)
}

func (l *LoginService) IsWhiteIP(ctx *gin.Context) bool {
	if l.config == nil {
		return false
	}
	WhiteAdminIP := l.config.WhiteAdminIP
	if WhiteAdminIP == "" {
		return false
	}
	ipaddr := ctx.Request.RemoteAddr
	ip, _, err := net.SplitHostPort(ipaddr)
	if err != nil {
		ip = ipaddr
	}
	if ip == "" {
		return false
	}
	ipnet := net.ParseIP(ip)
	if ipnet == nil {
		return false
	}
	adminips := strings.Split(WhiteAdminIP, ",")
	for _, s := range adminips {
		s = strings.TrimSpace(s)
		if s == "" {
			continue
		}
		if strings.Contains(s, "/") {
			_, netadmin, err := net.ParseCIDR(s)
			if err != nil {
				fmt.Printf("Error parsing CIDR: %v\n", err)
				continue
			}
			if netadmin.Contains(ipnet) {
				return true
			}
		} else {
			netadmin := net.ParseIP(s)
			if netadmin != nil && netadmin.Equal(ipnet) {
				return true
			}
		}
	}
	return false
}
