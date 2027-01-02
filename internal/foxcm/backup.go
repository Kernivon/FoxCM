package foxcm

import (
	"context"
	"fmt"
	"log"
	"net/http"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"github.com/gin-gonic/gin"
)

const backupTimeLayout = "20060102-150405"

// startBackupLoop launches the periodic SQLite snapshot goroutine. The loop
// runs one backup immediately at startup and then every BackupInterval.
func (a *App) startBackupLoop() {
	if a.cfg.BackupInterval <= 0 || a.cfg.BackupDir == "" {
		return
	}
	ctx, cancel := context.WithCancel(context.Background())
	a.backupCancel = cancel
	a.backupWG.Add(1)
	go func() {
		defer a.backupWG.Done()
		if _, err := a.runBackup(); err != nil {
			log.Printf("启动备份失败: %v", err)
		}
		ticker := time.NewTicker(a.cfg.BackupInterval)
		defer ticker.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-ticker.C:
				if _, err := a.runBackup(); err != nil {
					log.Printf("定时备份失败: %v", err)
				}
			}
		}
	}()
}

// runBackup takes a consistent SQLite snapshot using VACUUM INTO (safe while
// WAL writers are active), copies the active config file, and prunes old
// snapshots beyond BackupKeep. It returns the snapshot path.
func (a *App) runBackup() (string, error) {
	if a.cfg.BackupDir == "" {
		return "", fmt.Errorf("未配置备份目录")
	}
	if err := os.MkdirAll(a.cfg.BackupDir, 0700); err != nil {
		return "", err
	}
	now := time.Now()
	stamp := now.Format(backupTimeLayout)
	dest := filepath.Join(a.cfg.BackupDir, "foxcm-"+stamp+".db")
	if _, err := os.Stat(dest); err == nil {
		dest = filepath.Join(a.cfg.BackupDir, "foxcm-"+stamp+"-"+fmt.Sprintf("%06d", now.Nanosecond()/1000)+".db")
	}
	if a.store == nil || a.store.db == nil {
		return "", fmt.Errorf("数据库尚未初始化")
	}
	a.store.mu.RLock()
	_, err := a.store.db.Exec(`VACUUM INTO ?`, dest)
	a.store.mu.RUnlock()
	if err != nil {
		// VACUUM INTO refuses to overwrite an existing file.
		return "", err
	}
	_ = os.Chmod(dest, 0600)

	if a.cfg.ConfigFile != "" {
		if data, err := os.ReadFile(a.cfg.ConfigFile); err == nil {
			configDest := filepath.Join(a.cfg.BackupDir, "config-"+stamp+".env")
			if writeErr := os.WriteFile(configDest, data, 0600); writeErr != nil {
				log.Printf("备份配置文件失败: %v", writeErr)
			}
		}
	}
	a.pruneBackups()
	return dest, nil
}

func (a *App) pruneBackups() {
	keep := a.cfg.BackupKeep
	if keep <= 0 {
		keep = 7
	}
	for _, prefix := range []string{"foxcm-", "config-"} {
		entries, err := os.ReadDir(a.cfg.BackupDir)
		if err != nil {
			return
		}
		var names []string
		for _, entry := range entries {
			if entry.IsDir() {
				continue
			}
			name := entry.Name()
			if strings.HasPrefix(name, prefix) && (strings.HasSuffix(name, ".db") || strings.HasSuffix(name, ".env")) {
				names = append(names, name)
			}
		}
		sort.Strings(names)
		for len(names) > keep {
			_ = os.Remove(filepath.Join(a.cfg.BackupDir, names[0]))
			names = names[1:]
		}
	}
}

// handleHealthz is an unauthenticated liveness/readiness probe for uptime
// monitors. It checks the SQLite connection and that the data directory is
// writable.
func (a *App) handleHealthz(c *gin.Context) {
	status := http.StatusOK
	dbStatus := "ok"
	if a.store == nil || a.store.db == nil {
		status = http.StatusServiceUnavailable
		dbStatus = "unavailable"
	} else if err := a.store.db.Ping(); err != nil {
		status = http.StatusServiceUnavailable
		dbStatus = "error"
	} else {
		a.store.mu.RLock()
		for _, v := range a.store.videos {
			_ = v
			break
		}
		a.store.mu.RUnlock()
	}
	dirStatus := "ok"
	probe, err := os.CreateTemp(a.cfg.DataDir, ".healthz-*")
	if err != nil {
		dirStatus = "readonly"
		status = http.StatusServiceUnavailable
	} else {
		name := probe.Name()
		probe.Close()
		_ = os.Remove(name)
	}
	c.JSON(status, gin.H{
		"status":   map[bool]string{true: "ok", false: "degraded"}[status == http.StatusOK],
		"version":  Version,
		"database": dbStatus,
		"data_dir": dirStatus,
		"time":     time.Now().UTC().Format(time.RFC3339),
	})
}
