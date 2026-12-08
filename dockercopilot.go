package main

import (
	"embed"
	"flag"
	"fmt"
	"go/types"
	"io/fs"
	"log"
	"net/http"
	"os"
	"strings"
	"sync"

	"github.com/onlyLTY/dockerCopilot/internal/config"
	"github.com/onlyLTY/dockerCopilot/internal/handler"
	"github.com/onlyLTY/dockerCopilot/internal/module"
	"github.com/onlyLTY/dockerCopilot/internal/settings"
	"github.com/onlyLTY/dockerCopilot/internal/templates"
	"github.com/onlyLTY/dockerCopilot/internal/svc"
	"github.com/onlyLTY/dockerCopilot/internal/utiles"
	"github.com/robfig/cron/v3"
	"github.com/zeromicro/go-zero/core/conf"
	"github.com/zeromicro/go-zero/core/logx"
	"github.com/zeromicro/go-zero/rest"
	"github.com/zeromicro/go-zero/rest/httpx"
	"github.com/zeromicro/x/errors"
	xhttp "github.com/zeromicro/x/http"
)

//go:embed front/*
var embeddedFront embed.FS

//go:embed templates/*
var embeddedTemplates embed.FS

var configFile = flag.String("f", "etc/dockerCopilot.yaml", "the config file")

type UnauthorizedResponse struct {
	Code int                    `json:"code"`
	Msg  string                 `json:"msg"`
	Data map[string]interface{} `json:"data"`
}

func main() {
	logDir := "./logs"
	ErrSetupLog := SetupLog(logDir)
	if ErrSetupLog != nil {
		logx.Errorf("failed to setup log: %v", ErrSetupLog)
		os.Exit(1)
	}
	logx.SetLevel(logx.InfoLevel)

	flag.Parse()
	var c config.Config
	err := conf.Load(*configFile, &c, conf.UseEnv())
	if err != nil {
		logx.Errorf("无法加载配置文件出错: %v", err)
		logx.Errorf("请确认secretKey设置正确，要求至少八位且非纯数字")
		os.Exit(1)
	}
	// rest.WithJwt 会对长度不足的 secret 直接 panic；这里提前校验，避免"启动即崩"。
	if err := validateAccessSecret(c.Auth.AccessSecret); err != nil {
		logx.Errorf("secretKey 配置无效: %v", err)
		os.Exit(1)
	}
	server := rest.MustNewServer(c.RestConf, rest.WithUnauthorizedCallback(
		func(w http.ResponseWriter, r *http.Request, err error) {
			response := UnauthorizedResponse{
				Code: http.StatusUnauthorized, // 401
				Msg:  "未授权",
				Data: map[string]interface{}{},
			}
			httpx.WriteJson(w, http.StatusUnauthorized, response)
		}))
	defer server.Stop()
	// 全局拦截已登出的 JWT（在路由鉴权之前/之后都会执行，两处都能挡住）。
	server.Use(module.TokenRevocationMiddleware)
	settings.Init()
	ctx := svc.NewServiceContext(c)

	// Ensure data directory and config exist (Auto-init)
	dataDir := "/data/config/image"
	if err := os.MkdirAll(dataDir, 0755); err != nil {
		logx.Errorf("Failed to create data directory: %v", err)
	}

	imageLogosPath := "/data/config/imageLogos.js"
	if _, err := os.Stat(imageLogosPath); os.IsNotExist(err) {
		defaultConfig := []byte(`// 自定义镜像logo配置
export const customImageLogos = {
};
`)
		if err := os.WriteFile(imageLogosPath, defaultConfig, 0644); err != nil {
			logx.Errorf("Failed to create default imageLogos.js: %v", err)
		}
	}

	list, err := utiles.GetImagesList(ctx)
	if err != nil {
		// 启动时 Docker 尚未就绪是常态：记日志继续，交给每小时的任务重试
		logx.Errorf("启动时获取镜像列表失败: %v", err)
	}
	go func() {
		ctx.HubImageInfo.CheckUpdate(list)
		utiles.NotifyAvailable(ctx)
	}()
	corndanmu := cron.New(cron.WithParser(cron.NewParser(
		cron.Minute | cron.Hour | cron.Dom | cron.Month | cron.Dow,
	)))
	_, err = corndanmu.AddFunc("30 * * * *", func() {
		list, err := utiles.GetImagesList(ctx)
		if err != nil {
			// 定时任务里 panic 会带崩整个进程，这里只记日志等下一轮
			logx.Errorf("定时检查更新：获取镜像列表失败: %v", err)
			return
		}
		ctx.HubImageInfo.CheckUpdate(list)
		utiles.NotifyAvailable(ctx)
	})
	if err != nil {
		logx.Errorf("panic添加定时任务出错: %v", err)
		panic(err)
	}
	// 自动更新的时刻可以由 UI 改：配置一变就重建这个 cron 条目
	var autoUpdateEntry cron.EntryID
	var autoUpdateMu sync.Mutex
	rebuildAutoUpdate := func() {
		autoUpdateMu.Lock()
		defer autoUpdateMu.Unlock()
		if autoUpdateEntry != 0 {
			corndanmu.Remove(autoUpdateEntry)
			autoUpdateEntry = 0
		}
		if !utiles.AutoUpdateEnabled() {
			logx.Info("定时自动更新：未开启")
			return
		}
		entryID, addErr := corndanmu.AddFunc(utiles.AutoUpdateCron(), func() {
			logx.Info("定时自动更新：开始")
			utiles.AutoUpdateOnce(ctx)
		})
		if addErr != nil {
			logx.Errorf("定时自动更新：cron 表达式无效（%s）: %v", utiles.AutoUpdateCron(), addErr)
			return
		}
		autoUpdateEntry = entryID
		logx.Infof("定时自动更新已开启: %s", utiles.AutoUpdateCron())
	}
	rebuildAutoUpdate()
	// Update 已在锁外调用回调，这里同步执行即可，避免多个 goroutine 并发重建。
	settings.OnChange(rebuildAutoUpdate)
	corndanmu.Start()
	defer corndanmu.Stop()
	httpx.SetErrorHandler(func(err error) (int, any) {
		switch e := err.(type) {
		case *errors.CodeMsg:
			return http.StatusOK, xhttp.BaseResponse[types.Nil]{
				Code: e.Code,
				Msg:  e.Msg,
			}
		default:
			return http.StatusOK, xhttp.BaseResponse[types.Nil]{
				Code: 50000,
				Msg:  err.Error(),
			}
		}
	})
	// 加载模板目录（M3b 模板中心）
	if tplErr := templates.SetFS(embeddedTemplates); tplErr != nil {
		logx.Errorf("模板加载失败（不影响核心功能）: %v", tplErr)
	}
	handler.RegisterHandlers(server, ctx)
	RegisterHandlers(server)
	fmt.Printf("Starting server at %s:%d...\n", c.Host, c.Port)
	logx.Info("程序版本" + config.Version)
	server.Start()
}
func RegisterHandlers(engine *rest.Server) {
	frontFS, err := fs.Sub(embeddedFront, "front")
	if err != nil {
		log.Fatal(err)
	}

	frontFileServer := utiles.GzipStatic(http.StripPrefix("/manager", http.FileServer(http.FS(frontFS))))

	assetsHandler := utiles.GzipStatic(http.FileServer(http.FS(frontFS)))

	// Serve custom icons
	iconFileServer := http.StripPrefix("/src/config/image/", http.FileServer(http.Dir("/data/config/image")))
	engine.AddRoutes(
		[]rest.Route{
			{
				Method: http.MethodGet,
				Path:   "/src/config/image/:file",
				Handler: func(w http.ResponseWriter, r *http.Request) {
					iconFileServer.ServeHTTP(w, r)
				},
			},
		},
	)

	engine.AddRoutes(
		[]rest.Route{
			{
				Method: http.MethodGet,
				Path:   "/manager",
				Handler: func(w http.ResponseWriter, r *http.Request) {
					frontFileServer.ServeHTTP(w, r)
				},
			},
			{
				Method: http.MethodGet,
				Path:   "/manager/:path",
				Handler: func(w http.ResponseWriter, r *http.Request) {
					frontFileServer.ServeHTTP(w, r)
				},
			},
			{
				Method: http.MethodGet,
				Path:   "/manager/assets/:path",
				Handler: func(w http.ResponseWriter, r *http.Request) {
					frontFileServer.ServeHTTP(w, r)
				},
			},
			{
				Method: http.MethodGet,
				Path:   "/assets/:path",
				Handler: func(w http.ResponseWriter, r *http.Request) {
					assetsHandler.ServeHTTP(w, r)
				},
			},
		},
	)
}

// validateAccessSecret 校验 JWT 签名密钥，避免把空/弱密钥带进 rest.WithJwt。
func validateAccessSecret(secret string) error {
	if len(secret) < 8 {
		return fmt.Errorf("至少需要 8 位")
	}
	if strings.Trim(secret, "0123456789") == "" {
		return fmt.Errorf("不能是纯数字")
	}
	return nil
}

// 检查并创建日志目录
func ensureLogDirectory(logDir string) error {
	if _, err := os.Stat(logDir); os.IsNotExist(err) {
		return os.MkdirAll(logDir, 0755) // 创建目录并设置权限
	}
	return nil
}

// SetupLog 初始化日志设置
func SetupLog(logDir string) error {
	// 检查日志目录是否存在
	if err := ensureLogDirectory(logDir); err != nil {
		return fmt.Errorf("failed to create log directory: %v", err)
	}

	logConf := logx.LogConf{
		Path:     logDir,
		Level:    "info",
		KeepDays: 7,
		Compress: true,
		Mode:     "file",
	}
	logx.MustSetup(logConf)
	logx.AddWriter(logx.NewWriter(os.Stdout))
	return nil
}
