// Command foxcm 启动 FoxCM 视频分享站点。
package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"log"
	"net/http"
	"os"
	"os/signal"
	"strings"
	"syscall"
	"time"

	"foxcm/internal/foxcm"
)

func main() {
	showVersion := flag.Bool("version", false, "print FoxCM version and exit")
	flag.Parse()
	if *showVersion {
		fmt.Printf("FoxCM %s\n", foxcm.Version)
		return
	}

	cfg, err := foxcm.LoadAppConfig()
	if err != nil {
		log.Fatalf("FoxCM 配置加载失败: %v", err)
	}
	app, err := foxcm.NewApp(cfg)
	if err != nil {
		log.Fatalf("FoxCM 启动失败: %v", err)
	}
	defer func() { _ = app.Close() }()
	server := &http.Server{
		Addr:              cfg.Addr,
		Handler:           app.Router(),
		ReadHeaderTimeout: 15 * time.Second,
		IdleTimeout:       120 * time.Second,
	}

	go func() {
		listenURL := cfg.Addr
		if strings.HasPrefix(listenURL, ":") {
			listenURL = "localhost" + listenURL
		}
		log.Printf("FoxCM %s 已启动: http://%s", foxcm.Version, listenURL)
		if err := server.ListenAndServe(); err != nil && !errors.Is(err, http.ErrServerClosed) {
			log.Fatalf("服务运行失败: %v", err)
		}
	}()

	stop := make(chan os.Signal, 1)
	signal.Notify(stop, syscall.SIGINT, syscall.SIGTERM)
	<-stop
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	if err := server.Shutdown(ctx); err != nil {
		log.Printf("服务关闭异常: %v", err)
	}
}
