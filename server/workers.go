package main

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"

	"fuzhan/internal/appconfig"
	"fuzhan/internal/index"
	"fuzhan/internal/models"
	"fuzhan/internal/openapi"
	"fuzhan/internal/utils"

	"github.com/robfig/cron/v3"
	"gorm.io/gorm"
)

// runFTPWorker 运行 FTP 服务器，响应上下文取消时优雅关闭
func (rt *runCtx) runFTPWorker(ctx context.Context, ftpHandler interface {
	Start() error
	Stop()
}) {
	if err := ftpHandler.Start(); err != nil {
		utils.Warn("FTP服务器启动失败", utils.Err(err))
	}
	<-ctx.Done()
	ftpHandler.Stop()
}

// runCronJob 按 5 段 cron 表达式周期执行 fn，直到 ctx 结束。
// expr 为空或解析失败时回退 defaultExpr；每 30 秒唤醒一次以便及时响应停止信号。
func (rt *runCtx) runCronJob(ctx context.Context, name, expr, defaultExpr string, fn func()) {
	parser := cron.NewParser(cron.Minute | cron.Hour | cron.Dom | cron.Month | cron.Dow)
	if strings.TrimSpace(expr) == "" {
		expr = defaultExpr
	}
	schedule, err := parser.Parse(expr)
	if err != nil {
		utils.Warn(name+" cron 表达式无效，回退默认值",
			utils.String("cron", expr), utils.String("default", defaultExpr), utils.Err(err))
		schedule, err = parser.Parse(defaultExpr)
		if err != nil {
			utils.Error(name+"默认 cron 表达式无效，作业不启动", utils.Err(err))
			return
		}
	}
	next := schedule.Next(time.Now())
	utils.Info(name+"下次执行时间",
		utils.String("cron", expr), utils.String("next", next.Format("2006-01-02 15:04:05")))

	for {
		wait := time.Until(next)
		if wait < 0 {
			wait = 0
		}
		timer := time.NewTimer(minDuration(wait, 30*time.Second))
		select {
		case <-ctx.Done():
			timer.Stop()
			return
		case <-timer.C:
		}
		if time.Now().Before(next) {
			continue
		}
		fn()
		next = schedule.Next(time.Now())
		utils.Info(name+"下次执行时间",
			utils.String("cron", expr), utils.String("next", next.Format("2006-01-02 15:04:05")))
	}
}

// runCleanupWorker 清理过期上传会话、临时上传分片会话与过期临时文件（启动时 + 按 cron 周期）
func (rt *runCtx) runCleanupWorker(ctx context.Context) {
	taskService := rt.taskService
	uploadSessionHandler := rt.uploadSessionHandler
	privateUploadHandler := rt.privateUploadHandler
	tempHandler := rt.tempHandler

	// 执行一次临时存储清理（上传会话、临时上传分片会话、过期临时文件），并写入任务记录
	runCleanupOnce := func(trigger string) {
		task, err := taskService.CreateTask("cleanup", "临时存储清理", trigger)
		if err != nil {
			utils.Warn("创建临时存储清理任务失败", utils.Err(err))
		} else {
			_ = taskService.StartTask(task.ID)
		}

		utils.Info("开始临时存储清理", utils.String("trigger", trigger))
		var cleaned []string
		if n, cerr := uploadSessionHandler.CleanupExpiredSessions(); cerr != nil {
			utils.Warn("清理过期上传会话失败", utils.Err(cerr))
		} else {
			cleaned = append(cleaned, fmt.Sprintf("清理公开上传会话 %d 个", n))
		}
		cleaned = append(cleaned, fmt.Sprintf("清理私有上传会话 %d 个", privateUploadHandler.CleanupExpiredSessions()))
		cleaned = append(cleaned, fmt.Sprintf("清理临时上传会话 %d 个", tempHandler.CleanupTempSessions()))
		cleaned = append(cleaned, fmt.Sprintf("清理临时文件 %d 个", tempHandler.CleanupExpiredFiles()))
		details := strings.Join(cleaned, "，")
		if task != nil {
			_ = taskService.UpdateTaskDetails(task.ID, details)
		}
		utils.Info("临时存储清理完成", utils.String("trigger", trigger))

		if task != nil {
			_ = taskService.CompleteTask(task.ID)
		}
	}

	// 启动时立即执行一次清理，之后按 cron 表达式周期执行（默认每小时整点）
	runCleanupOnce("startup")
	rt.runCronJob(ctx, "临时存储清理",
		appconfig.GlobalConfig.Index.CleanupCronExpression, "0 * * * *",
		func() { runCleanupOnce("timer") })
}

// runMessageRetentionWorker 每日清理超过保留期的消息中心消息（默认凌晨 4 点）
func (rt *runCtx) runMessageRetentionWorker(ctx context.Context) {
	if rt.messageService == nil {
		<-ctx.Done()
		return
	}
	runOnce := func(trigger string) {
		deleted, err := rt.messageService.Cleanup()
		if err != nil {
			utils.Warn("清理过期消息失败", utils.Err(err))
			return
		}
		if deleted > 0 {
			utils.Info("过期消息清理完成",
				utils.String("trigger", trigger),
				utils.Int64("deleted", deleted),
				utils.String("retention", rt.messageService.Retention().String()))
		}
	}
	runOnce("startup")
	rt.runCronJob(ctx, "消息保留期清理", "0 4 * * *", "0 4 * * *", func() { runOnce("timer") })
}

// runApiKeyCallRetentionWorker 每日清理超过保留期的 API Key 调用审计明细（默认凌晨 4:30）
func (rt *runCtx) runApiKeyCallRetentionWorker(ctx context.Context) {
	if rt.apiKeyCallRepo == nil {
		<-ctx.Done()
		return
	}
	runOnce := func(trigger string) {
		before := time.Now().UTC().AddDate(0, 0, -openapi.ApiKeyCallRetentionDays)
		deleted, err := rt.apiKeyCallRepo.PurgeBefore(before)
		if err != nil {
			utils.Warn("清理过期 API Key 调用审计失败", utils.Err(err))
			return
		}
		if deleted > 0 {
			utils.Info("过期 API Key 调用审计清理完成",
				utils.String("trigger", trigger),
				utils.Int64("deleted", deleted),
				utils.Int("retention_days", openapi.ApiKeyCallRetentionDays))
		}
	}
	runOnce("startup")
	rt.runCronJob(ctx, "API Key 调用审计保留期清理", "30 4 * * *", "30 4 * * *", func() { runOnce("timer") })
}

// runDBCleanupWorker 按配置周期清理数据库内的日志类数据
// （登录日志 login_logs、安全事件 security_events、降级埋点 lite_fallback_events）。
// 默认关闭：审计数据默认不自动删除，需管理员在设置页显式开启并确认保留天数。
func (rt *runCtx) runDBCleanupWorker(ctx context.Context) {
	db := rt.db
	if db == nil {
		<-ctx.Done()
		return
	}

	cleanupOnce := func(trigger string) {
		cfg := appconfig.GlobalConfig.Logs
		if !cfg.AutoCleanupEnabled {
			return
		}
		retentionDays := cfg.EffectiveRetentionDays()
		before := time.Now().UTC().AddDate(0, 0, -retentionDays)

		var summaries []string
		for _, target := range []struct {
			name  string
			model interface{}
		}{
			{"登录日志", &models.LoginLog{}},
			{"安全事件", &models.SecurityEvent{}},
			{"降级埋点", &models.LiteFallbackEvent{}},
			{"引流埋点", &models.ReferrerVisit{}},
		} {
			deleted, err := purgeBeforeBatched(db, target.model, before)
			if err != nil {
				utils.Warn("数据库日志清理失败",
					utils.String("table", target.name), utils.Err(err))
				continue
			}
			summaries = append(summaries, fmt.Sprintf("%s %d 条", target.name, deleted))
		}
		utils.Info("数据库日志清理完成",
			utils.String("trigger", trigger),
			utils.String("detail", strings.Join(summaries, "，")),
			utils.Int("retention_days", retentionDays))
	}

	// 启动时先执行一次（仅开启时生效），之后按配置周期执行
	cleanupOnce("startup")

	// 周期解析结果保存在循环内，保存配置后自动按新表达式重算下次执行时间（热生效），
	// 因此这里不复用 runCronJob（它在启动时固定表达式）。
	parser := cron.NewParser(cron.Minute | cron.Hour | cron.Dom | cron.Month | cron.Dow)
	const defaultExpr = "0 5 * * *"
	var (
		curExpr string
		sched   cron.Schedule
		next    time.Time
	)
	ticker := time.NewTicker(30 * time.Second)
	defer ticker.Stop()

	for {
		expr := appconfig.GlobalConfig.Logs.EffectiveCleanupCron()
		if expr != curExpr || sched == nil {
			parsed, err := parser.Parse(expr)
			if err != nil {
				utils.Warn("数据库日志清理 cron 表达式无效，回退默认值",
					utils.String("cron", expr), utils.String("default", defaultExpr), utils.Err(err))
				parsed, _ = parser.Parse(defaultExpr)
				expr = defaultExpr
			}
			sched = parsed
			curExpr = expr
			next = sched.Next(time.Now())
			utils.Info("数据库日志清理下次执行时间",
				utils.String("cron", expr), utils.String("next", next.Format("2006-01-02 15:04:05")))
		}

		if !next.IsZero() && !time.Now().Before(next) {
			cleanupOnce("timer")
			next = sched.Next(time.Now())
			utils.Info("数据库日志清理下次执行时间",
				utils.String("cron", curExpr), utils.String("next", next.Format("2006-01-02 15:04:05")))
		}

		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
		}
	}
}

// purgeBeforeBatched 分批删除 created_at 早于 before 的记录，避免大表一次性删除产生长事务。
// batchSize 控制单批条数（默认 2000），直到没有可删记录为止。
func purgeBeforeBatched(db *gorm.DB, model interface{}, before time.Time) (int64, error) {
	const batchSize = 2000
	var total int64
	for {
		var ids []uint
		if err := db.Model(model).Where("created_at < ?", before).
			Limit(batchSize).Pluck("id", &ids).Error; err != nil {
			return total, err
		}
		if len(ids) == 0 {
			return total, nil
		}
		res := db.Where("id IN ?", ids).Delete(model)
		total += res.RowsAffected
		if res.Error != nil {
			return total, res.Error
		}
		if len(ids) < batchSize {
			return total, nil
		}
	}
}

// runIndexScanWorker 启动时按 scope 检测索引表是否为空，为空则触发全量扫描
func (rt *runCtx) runIndexScanWorker(ctx context.Context) {
	// 启动时检测各 scope 的索引表是否为空，为空则触发全量扫描
	// 应用配置的扫描延迟，避免阻塞启动
	scanDelay := rt.cfg.Index.ScanStartDelaySeconds
	if scanDelay <= 0 {
		scanDelay = 10 // 默认延迟 10 秒
	}
	utils.Info("[启动] 等待索引扫描延迟",
		utils.Int("delay_seconds", scanDelay))

	// 等待延迟或上下文取消
	timer := time.NewTimer(time.Duration(scanDelay) * time.Second)
	select {
	case <-timer.C:
	case <-ctx.Done():
		timer.Stop()
		return
	}
	timer.Stop()

	utils.Info("[启动] 开始索引扫描检查")

	scopes := []struct {
		scope index.ScanScope
		name  string
	}{
		{index.ScanScopePublic, "公开文件"},
		{index.ScanScopeTemp, "临时文件"},
	}

	for _, s := range scopes {
		// 检查 scope 对应的功能是否已启用
		switch s.scope {
		case index.ScanScopeTemp:
			if !appconfig.GetConfig().Storage.Temp.Enabled {
				utils.Info("临时文件索引扫描已跳过（临时文件功能未启用）")
				continue
			}
		}
		// 检查扫描是否正在进行中
		progress := rt.indexService.GetScanProgressByScope(s.scope)
		if progress.Status == index.ScanStatusRunning {
			utils.Info(s.name + "索引扫描正在进行中, 跳过")
			continue
		}

		utils.Info(s.name + "索引表, 启动初始扫描")
		if err := rt.indexService.StartScanByScope(s.scope, "startup"); err != nil {
			utils.Error(s.name+"初始扫描启动失败", utils.Err(err))
		}
	}
}

// runScanTimerWorker 等待初始扫描完成后启动定时扫描与文件监听器
func (rt *runCtx) runScanTimerWorker(ctx context.Context) {
	// 等待初始扫描完成后再启动定时扫描
	pollTicker := time.NewTicker(5 * time.Second)
	defer pollTicker.Stop()

	for {
		progress := rt.indexService.GetScanProgress()
		if progress.Status == index.ScanStatusIdle ||
			progress.Status == index.ScanStatusCompleted ||
			progress.Status == index.ScanStatusFailed {
			break
		}
		select {
		case <-pollTicker.C:
			continue
		case <-ctx.Done():
			return
		}
	}

	rt.indexService.StartScanTimer()

	// 启动文件监听器（实时增量索引）
	rt.indexService.StartWatcher()

	// 注册配置变更回调（热生效：设置页面保存后自动重启定时器和监听器）
	appconfig.AddOnSaveHook(func() {
		rt.indexService.RestartScanTimer()
		rt.indexService.RestartWatcher()
	})

	<-ctx.Done()
	rt.indexService.StopScanTimer()
}

// runConsistencyCheckWorker 按 cron 表达式定期执行索引与文件系统的一致性校验
func (rt *runCtx) runConsistencyCheckWorker(ctx context.Context) {
	// 等待初始扫描完成后再启动一致性校验（不设超时）
	pollTicker := time.NewTicker(5 * time.Second)
	defer pollTicker.Stop()

	for {
		progress := rt.indexService.GetScanProgress()
		if progress.Status == index.ScanStatusIdle ||
			progress.Status == index.ScanStatusCompleted ||
			progress.Status == index.ScanStatusFailed {
			break
		}
		select {
		case <-pollTicker.C:
			continue
		case <-ctx.Done():
			return
		}
	}

	rt.runCronJob(ctx, "索引一致性检查",
		appconfig.GlobalConfig.Index.ConsistencyCheckCronExpression, "0 3 * * *",
		func() {
			// 全量扫描进行中时跳过本次校验，避免与扫描写盘竞争
			if rt.indexService.GetScanProgress().Status == index.ScanStatusRunning {
				utils.Info("一致性校验跳过: 全量扫描进行中")
				return
			}
			utils.Info("开始定期一致性校验")
			if _, err := rt.indexService.RunConsistencyCheck(ctx); err != nil {
				utils.Error("一致性校验失败", utils.Err(err))
			}
		})
}

// runSearchReconcileWorker 按 cron 表达式定期对文件名检索索引执行对齐
func (rt *runCtx) runSearchReconcileWorker(ctx context.Context) {
	idxSearch := rt.idxSearch
	taskService := rt.taskService

	// 等待初始扫描完成后再启动检索索引对齐（依赖索引表已就绪）
	pollTicker := time.NewTicker(5 * time.Second)
	defer pollTicker.Stop()

	for {
		progress := rt.indexService.GetScanProgress()
		if progress.Status == index.ScanStatusIdle ||
			progress.Status == index.ScanStatusCompleted ||
			progress.Status == index.ScanStatusFailed {
			break
		}
		select {
		case <-pollTicker.C:
			continue
		case <-ctx.Done():
			return
		}
	}

	// 检索索引未打开时跳过（启动时初始化失败）
	if idxSearch == nil {
		utils.Info("检索索引未可用，检索索引对齐任务不启动")
		<-ctx.Done()
		return
	}

	// 执行一次检索索引对齐（默认每天 05:00，与定时扫描错开，可在设置页配置）
	getReconcileCron := func() string {
		expr := appconfig.GlobalConfig.Index.SearchReconcileCronExpression
		if expr == "" {
			return "0 5 * * *"
		}
		return expr
	}

	runReconcileOnce := func(trigger string) {
		// 全量扫描进行中时跳过，避免与扫描写盘竞争
		if p := rt.indexService.GetScanProgress(); p.Status == index.ScanStatusRunning {
			utils.Info("检索索引对齐跳过: 全量扫描进行中")
			return
		}
		task, err := taskService.CreateTask("search_reconcile", "检索索引对齐", "timer")
		if err != nil {
			utils.Warn("创建检索索引对齐任务失败", utils.Err(err))
			return
		}
		if err := taskService.StartTask(task.ID); err != nil {
			utils.Warn("启动检索索引对齐任务失败", utils.Err(err))
		}
		utils.Info("开始检索索引对齐", utils.String("trigger", trigger))
		res, rerr := idxSearch.ReconcileIndex(ctx, rt.db, func(done, total int64) {
			p := 0
			if total > 0 {
				p = int(done * 100 / total)
			}
			_ = taskService.UpdateTaskProgress(task.ID, p, done, total)
		})
		if rerr != nil {
			// 关闭/热重启导致的取消不是失败：保留任务为进行中，下次启动重新对齐
			if errors.Is(rerr, context.Canceled) || errors.Is(rerr, context.DeadlineExceeded) {
				utils.Info("检索索引对齐已取消", utils.String("trigger", trigger))
				return
			}
			_ = taskService.FailTask(task.ID, rerr.Error())
			utils.Error("检索索引对齐失败", utils.Err(rerr))
			return
		}
		_ = taskService.UpdateTaskDetails(task.ID, fmt.Sprintf(
			"建立索引 %d，补充索引 %d，移除孤儿 %d", res.IndexedTotal, res.MissingIndexed, res.OrphansRemoved))
		_ = taskService.CompleteTask(task.ID)
		utils.Info("检索索引对齐完成",
			utils.Int64("indexed_total", res.IndexedTotal),
			utils.Int64("missing_indexed", res.MissingIndexed),
			utils.Int64("orphans_removed", res.OrphansRemoved))
	}

	// 定时循环（配置变更会触发 worker 热重启，从而重新读取 cron）
	parser := cron.NewParser(cron.Minute | cron.Hour | cron.Dom | cron.Month | cron.Dow)
	cronExpr := getReconcileCron()
	schedule, err := parser.Parse(cronExpr)
	if err != nil {
		utils.Warn("检索索引对齐 cron 表达式无效，使用默认值",
			utils.String("cron", cronExpr), utils.Err(err))
		cronExpr = "0 5 * * *"
		schedule, _ = parser.Parse(cronExpr)
	}
	nextTime := schedule.Next(time.Now())
	utils.Info("检索索引对齐下次执行时间",
		utils.String("cron", cronExpr),
		utils.String("next", nextTime.Format("2006-01-02 15:04:05")))

	for {
		select {
		case <-ctx.Done():
			utils.Info("检索索引对齐 worker 已停止")
			return
		default:
		}
		if !time.Now().Before(nextTime) {
			runReconcileOnce(cronExpr)
			nextTime = schedule.Next(time.Now())
			utils.Info("检索索引对齐下次执行时间",
				utils.String("next", nextTime.Format("2006-01-02 15:04:05")))
		}
		waitDuration := time.Until(nextTime)
		if waitDuration < 0 {
			waitDuration = 0
		}
		timer := time.NewTimer(minDuration(waitDuration, 30*time.Second))
		select {
		case <-ctx.Done():
			timer.Stop()
			utils.Info("检索索引对齐 worker 已停止")
			return
		case <-timer.C:
		}
	}
}

// minDuration 返回两个时长中较小的一个（Go 1.21 内建 min 的等价实现，
// 供 legacy/go1.20 分支在 Go 1.20 工具链下编译）。
func minDuration(a, b time.Duration) time.Duration {
	if a < b {
		return a
	}
	return b
}
