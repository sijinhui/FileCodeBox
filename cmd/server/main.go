package main

import (
	"context"
	"flag"
	"fmt"
	"log"
	"log/slog"
	"net"
	"net/http"
	"os"
	"os/signal"
	"runtime/debug"
	"strconv"
	"syscall"
	"time"
	_ "time/tzdata"

	"filecodebox/internal/api/handler/common"
	"filecodebox/internal/api/middleware"
	"filecodebox/internal/api/router"
	"filecodebox/internal/config"
	"filecodebox/internal/memory"
	"filecodebox/internal/repository"
	"filecodebox/internal/storage/backend"
	"filecodebox/internal/task"

	"filecodebox/internal/api/httpx"
)

func main() {
	var (
		configPath  string
		showVersion bool
		cleanNow    bool
	)
	flag.StringVar(&configPath, "c", "configs/config.yaml", "path to configuration file")
	flag.BoolVar(&showVersion, "v", false, "show version")
	flag.BoolVar(&cleanNow, "clean-now", false, "execute all cleanup tasks immediately and exit")
	flag.Parse()
	if err := setVersion(); err != nil {
		log.Fatal(err)
	}

	if showVersion {
		fmt.Printf("FileCodeBox %s\n", common.AppVersion)
		return
	}

	memory.Configure()
	if flag.NArg() != 0 {
		if err := adminCommand(flag.Args(), configPath); err != nil {
			log.Fatal(err)
		}
		return
	}
	// 1. 加载静态启动配置
	staticCfg, err := config.LoadStaticConfig(configPath)
	if err != nil {
		log.Fatalf("[FATAL] 加载配置文件失败: %v", err)
	}

	if err := configureLogging(staticCfg.Logging.Level); err != nil {
		log.Fatal(err)
	}
	slog.Info("正在启动 FileCodeBox", "version", common.AppVersion)
	idle, err := applyEnvironment(staticCfg)
	if err != nil {
		log.Fatal(err)
	}
	// 2. 初始化数据库连接并自动迁移数据表
	db, err := repository.InitDB(staticCfg.Database.DSN)
	if err != nil {
		log.Fatalf("[FATAL] 数据库初始化失败: %v", err)
	}
	conn, err := db.DB()
	if err != nil {
		log.Fatal(err)
	}
	defer conn.Close()

	// 3. 加载并同步动态配置
	dynCfg, err := repository.LoadDynamicConfig(db)
	if err != nil {
		log.Fatalf("[FATAL] 加载动态系统配置失败: %v", err)
	}

	if err := dynCfg.EnablePasskeys(os.Getenv("FCB_PASSKEY_ORIGIN")); err != nil {
		log.Fatal(err)
	}
	// 确保 JWTSecret 已初始化
	if err := repository.EnsureJWTSecret(db, dynCfg, staticCfg.Security.JWTSecret); err != nil {
		log.Fatalf("[FATAL] 初始化签名密钥失败: %v", err)
	}

	configMgr := config.NewConfigManager(dynCfg)
	activeDynCfg := configMgr.Get()
	slog.Info(fmt.Sprintf("动态业务配置已装载 (站点名称: %s, 存储引擎: %s)", activeDynCfg.Name, activeDynCfg.FileStorage))

	// 4. 初始化文件存储驱动
	storageDriver, err := backend.NewManager(db, configMgr, staticCfg, nil)
	if err != nil {
		log.Fatalf("[FATAL] 存储驱动初始化失败: %v", err)
	}
	defer storageDriver.Close()

	// 若指定了 --clean-now，则执行全量清理任务后退出
	if cleanNow {
		slog.Info("正在以单次执行模式运行垃圾回收与清理任务...")
		cleanCtx := context.Background()
		task.CleanExpiredFiles(cleanCtx, db, configMgr, storageDriver, staticCfg.Storage.Local.RootPath)
		task.CleanExpiredPresignSessions(cleanCtx, db, configMgr, storageDriver)
		task.CleanIncompleteUploads(cleanCtx, db, configMgr, storageDriver)
		slog.Info("单次垃圾回收与清理任务执行完毕")
		return
	}

	// 确保本地 NAS 目录存在
	_ = os.MkdirAll(staticCfg.GetLocalRoot(), 0755)

	// 5. 设置 HTTP 服务与路由
	r := httpx.New()
	if os.Getenv("ACCESS_LOG") == "true" || os.Getenv("ACCESS_LOG") == "" && os.Getenv("APP_ENV") != "production" {
		r.Use(middleware.AccessLogger(httpx.DefaultWriter))
	}
	r.Use(middleware.Recovery(httpx.DefaultErrorWriter))
	serverStartTime := time.Now()
	if err := db.Exec("UPDATE key_values SET value=? WHERE key='sys_start'", strconv.FormatInt(serverStartTime.UnixMilli(), 10)).Error; err != nil {
		log.Fatal(err)
	}

	// 注册全局路由表
	if err := router.SetupRouter(r, db, configMgr, storageDriver, staticCfg, serverStartTime); err != nil {
		log.Fatalf("[FATAL] 路由初始化失败: %v", err)
	}

	// 启动后台定时任务调度器
	taskScheduler := task.NewScheduler(db, configMgr, storageDriver, staticCfg.Storage.Local.RootPath)
	if err := taskScheduler.Start(); err != nil {
		slog.Warn(fmt.Sprintf("后台任务调度器启动异常: %v", err))
	}

	listenAddr := net.JoinHostPort(staticCfg.Server.Host, strconv.Itoa(staticCfg.Server.Port))
	srv := &http.Server{
		Addr:              listenAddr,
		Handler:           r,
		ReadHeaderTimeout: 15 * time.Second,
		IdleTimeout:       idle,
		MaxHeaderBytes:    64 << 10,
	}

	// Release the migration and password-verification working sets before
	// accepting uploads, even if this instance stays idle for a long time.
	debug.FreeOSMemory()

	// 6. 优雅启动与优雅停止
	go func() {
		slog.Info(fmt.Sprintf("服务正在监听: http://%s", listenAddr))
		if err := srv.ListenAndServe(); err != nil && err != http.ErrServerClosed {
			log.Fatalf("[FATAL] 服务监听异常: %v", err)
		}
	}()

	// 监听系统中断信号 (SIGINT, SIGTERM)
	quit := make(chan os.Signal, 1)
	signal.Notify(quit, syscall.SIGINT, syscall.SIGTERM)
	<-quit
	slog.Info("正在关闭服务...")

	// 优雅停止后台定时调度器
	<-taskScheduler.Stop().Done()

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()

	if err := srv.Shutdown(ctx); err != nil {
		log.Fatalf("[FATAL] 服务强制关闭: %v", err)
	}

	slog.Info("服务已优雅退出")
}
