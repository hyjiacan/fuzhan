package openapi

import (
	"encoding/hex"
	"encoding/json"
	"fmt"
	"net/http"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"fuzhan/internal/appconfig"
	"fuzhan/internal/auth"
	"fuzhan/internal/constants"
	"fuzhan/internal/models"
	"fuzhan/internal/repositories"
	"fuzhan/internal/utils"

	"github.com/gin-gonic/gin"
)

// 审计相关常量
const (
	// AuditWorkers API Key 调用审计写入器的默认 worker 数
	AuditWorkers = 2
	// AuditBuffer 审计写入队列上限（条）。审计是每个请求一条，需要比安全事件更大的缓冲，
	// 按约 500B/条估算，32768 条约 16MB，用于吸收突发流量。
	AuditBuffer = 32768
	// auditBatchSize 单批提交条数，降低逐条 insert 的写放大
	auditBatchSize = 200
	// auditFlushInterval 攒批落库的时间兜底
	auditFlushInterval = time.Second
	// ApiKeyCallRetentionDays 审计明细保留天数，超期由清理 worker 删除（避免明细表无界增长）
	ApiKeyCallRetentionDays = 90
	// auditDrainTimeout 退出时等待排空的上限：排空是尽力而为，DB 卡顿时不能让关闭流程无限期挂住
	auditDrainTimeout = 10 * time.Second
	// auditDedupCacheMax 窗口合并缓存的条目上限：超出后按比例淘汰一部分条目（不是整体清空），
	// 由 dedup_key 唯一索引兜底避免重复行，内存不会无界增长
	auditDedupCacheMax = 4096
)

// 审计中间件与鉴权闸门之间传递「本次请求使用了哪个 API Key」的上下文键。
// 成功时写入 keyID 与名称快照；鉴权失败时只写入 keyID 与拒绝原因（绝不写入 secret）。
const (
	apiKeyIDContextKey    = "apiKeyID"
	apiKeyRowIDContextKey = "apiKeyRowID"
	apiKeyNameContextKey  = "apiKeyName"
	apiKeyDenyReasonKey   = "apiKeyDenyReason"
)

// ApiKeyAuditWriter 有界异步 API Key 调用审计写入器。
//
// 审计是"每请求一条"的高频写入，绝不阻塞请求线程：固定 worker 消费有界缓冲，
// 缓冲写满时降级追加到应急 JSONL 文件，由下次启动回灌，做到不丢流水。
//
// 落库前按 models.LogDedupWindow 做重复合并：同一窗口内签名一致的调用累加到同一行
// （repeat_count 计次），高频轮询场景下写入量从「每请求一条」降为「每窗口一行 + 每秒一次更新」。
type ApiKeyAuditWriter struct {
	repo  repositories.ApiKeyCallStore
	ch    chan *models.ApiKeyCallLog
	done  chan struct{}
	wg    sync.WaitGroup
	once  sync.Once
	spill *utils.SpillWriter
	// cache 窗口合并缓存：合并键 -> 已落库行状态
	cache *utils.LogDedupCache
	// writeMu 串行化「缓存判读 + 落库」，避免多 worker 并发累加同一行时互相覆盖计数
	writeMu sync.Mutex
}

// NewApiKeyAuditWriter 创建审计写入器
func NewApiKeyAuditWriter(repo repositories.ApiKeyCallStore, workers, buffer int) *ApiKeyAuditWriter {
	if workers <= 0 {
		workers = 1
	}
	if buffer <= 0 {
		buffer = 256
	}
	w := &ApiKeyAuditWriter{
		repo:  repo,
		ch:    make(chan *models.ApiKeyCallLog, buffer),
		done:  make(chan struct{}),
		spill: utils.NewSpillWriter(filepath.Join(appconfig.WorkDir, "logs", "api-key-calls-spilled.jsonl")),
		cache: utils.NewLogDedupCache(auditDedupCacheMax),
	}
	for i := 0; i < workers; i++ {
		w.wg.Add(1)
		go w.worker()
	}
	return w
}

func (w *ApiKeyAuditWriter) worker() {
	defer w.wg.Done()
	batch := make([]*models.ApiKeyCallLog, 0, auditBatchSize)
	flush := func() {
		_ = w.writeBatch(batch)
		batch = batch[:0]
	}
	ticker := time.NewTicker(auditFlushInterval)
	defer ticker.Stop()
	for {
		select {
		case rec := <-w.ch:
			batch = append(batch, rec)
			if len(batch) >= auditBatchSize {
				flush()
			}
		case <-ticker.C:
			flush()
		case <-w.done:
			for {
				select {
				case rec := <-w.ch:
					batch = append(batch, rec)
					if len(batch) >= auditBatchSize {
						flush()
					}
				default:
					flush()
					return
				}
			}
		}
	}
}

// writeBatch 落库一批审计：先按合并键聚合，再分流「新行插入」与「已有行累加更新」。
func (w *ApiKeyAuditWriter) writeBatch(logs []*models.ApiKeyCallLog) error {
	// 1) 过滤空记录并补齐合并字段（应急回灌的历史记录同样会重算合并键）
	n := 0
	for _, rec := range logs {
		if rec == nil {
			continue
		}
		rec.NormalizeMerge()
		logs[n] = rec
		n++
	}
	if n == 0 {
		return nil
	}

	// 2) 同批内先聚合：一批里成片的相同调用只产生一次写库
	groups := make([]*models.ApiKeyCallLog, 0, n)
	byKey := make(map[string]*models.ApiKeyCallLog, n)
	for _, rec := range logs[:n] {
		if g, ok := byKey[rec.DedupKey]; ok {
			mergeApiKeyCall(g, rec)
			continue
		}
		byKey[rec.DedupKey] = rec
		groups = append(groups, rec)
	}

	// 3) 缓存判读与合并更新必须原子成对：缓存里存的是「绝对值」计数，两个 worker 并发执行
	//    「读缓存 → 加增量 → 覆盖写库」会互相把计数改小，所以这两步留在写锁内；
	//    新行插入不依赖其他条目的缓存绝对值，放到锁外执行，避免 DB 抖动时持锁做 IO
	//    拖慢另一个 worker（进而灌满缓冲区触发应急落盘）。
	w.writeMu.Lock()

	inserts := make([]*models.ApiKeyCallLog, 0, len(groups))
	sums := make(map[string]int64, len(groups))
	updates := make([]repositories.ApiKeyCallMerged, 0, len(groups))
	for _, g := range groups {
		count, sumMs := g.RepeatCount, g.DurationMs
		if count <= 0 {
			count = 1
			g.RepeatCount = 1
		}
		// 落库值为平均耗时：行代表 count 次调用，明细里展示的平均耗时才不会失真
		g.DurationMs = averageDuration(sumMs, count)
		if e, ok := w.cache.Get(g.DedupKey); ok {
			e.Repeat += count
			e.SumMs += sumMs
			e.LastSeen = g.LastSeenAt
			e.RequestID = g.RequestID
			w.cache.Put(g.DedupKey, e)
			updates = append(updates, repositories.ApiKeyCallMerged{
				ID:          e.RowID,
				RepeatCount: e.Repeat,
				DurationMs:  averageDuration(e.SumMs, e.Repeat),
				LastSeenAt:  e.LastSeen,
				RequestID:   e.RequestID,
			})
			continue
		}
		inserts = append(inserts, g)
		sums[g.DedupKey] = sumMs
	}

	var firstErr error
	if len(updates) > 0 {
		if err := w.repo.UpdateMerged(updates); err != nil {
			firstErr = err
			utils.Error("API Key 调用审计合并更新失败", utils.Int("count", len(updates)), utils.Err(err))
		}
	}
	// 更新与缓存判读已成对提交，立刻释放写锁：后面的插入不再需要持锁
	w.writeMu.Unlock()

	if len(inserts) > 0 {
		if err := w.repo.CreateBatch(inserts); err != nil {
			// 插入撞唯一约束时走回退累加；只有回退路径也没能落库，本批才算失败
			if aerr := w.adoptMerged(inserts, err); aerr != nil && firstErr == nil {
				firstErr = aerr
			}
		} else {
			for _, g := range inserts {
				w.cache.Put(g.DedupKey, utils.LogDedupEntry{
					RowID:     g.ID,
					Repeat:    g.RepeatCount,
					SumMs:     sums[g.DedupKey],
					LastSeen:  g.LastSeenAt,
					RequestID: g.RequestID,
				})
			}
		}
	}
	return firstErr
}

// adoptMerged 插入失败时的回退路径：多数是同窗口行已存在（进程重启或缓存淘汰后
// 合并键撞唯一约束），改为按键累加并回查主键，让后续刷新走更新而不是反复冲突。
//
// 返回 nil 表示这批记录在回退路径上已全部落库（插入冲突本身不算失败）；
// 只有「回退累加也没能落库」的记录才计入错误，避免调用方（应急文件回灌）
// 把已落库的数据当成失败重复回灌、把 repeat_count 重复累加。
func (w *ApiKeyAuditWriter) adoptMerged(inserts []*models.ApiKeyCallLog, cause error) error {
	utils.Warn("API Key 调用审计批量写入失败，回退为按合并键累加",
		utils.Int("count", len(inserts)), utils.Err(cause))
	keys := make([]string, 0, len(inserts))
	failed := 0
	for _, g := range inserts {
		if err := w.repo.AccumulateByDedupKey(g.DedupKey, g.RepeatCount, g.LastSeenAt, g.RequestID); err != nil {
			utils.Error("API Key 调用审计按合并键累加失败", utils.Err(err))
			failed++
			continue
		}
		keys = append(keys, g.DedupKey)
	}
	if len(keys) > 0 {
		rows, err := w.repo.LookupMerged(keys)
		if err != nil {
			// 回查只影响缓存回填，记录本身已落库，因此不视为失败
			utils.Warn("API Key 调用审计合并行回查失败", utils.Err(err))
		} else {
			for i := range rows {
				row := rows[i]
				w.cache.Put(row.DedupKey, utils.LogDedupEntry{
					RowID:     row.ID,
					Repeat:    row.RepeatCount,
					SumMs:     row.DurationMs * row.RepeatCount,
					LastSeen:  row.LastSeenAt,
					RequestID: row.RequestID,
				})
			}
		}
	}
	if failed > 0 {
		return fmt.Errorf("API Key 调用审计回退累加仍有 %d 条未落库", failed)
	}
	return nil
}

// mergeApiKeyCall 把 src 调用合并进 dst：累加次数与耗时总和，末次时间取更晚的一方。
func mergeApiKeyCall(dst, src *models.ApiKeyCallLog) {
	if src.RepeatCount <= 0 {
		src.RepeatCount = 1
	}
	dst.RepeatCount += src.RepeatCount
	// 分组期间 DurationMs 表示该组所有调用的耗时总和（落库前才换算成平均值）
	dst.DurationMs += src.DurationMs * src.RepeatCount
	if src.LastSeenAt.After(dst.LastSeenAt) {
		dst.LastSeenAt = src.LastSeenAt
		dst.RequestID = src.RequestID
	}
}

// averageDuration 计算合并后的平均耗时（count <= 0 时按 1 处理）
func averageDuration(sumMs, count int64) int64 {
	if count <= 0 {
		return sumMs
	}
	return sumMs / count
}

// Submit 提交一条审计记录；队列满时降级落盘，保证不阻塞请求
func (w *ApiKeyAuditWriter) Submit(rec *models.ApiKeyCallLog) bool {
	if rec == nil {
		return true
	}
	select {
	case w.ch <- rec:
		return true
	default:
	}
	select {
	case <-w.done:
		return false
	default:
	}
	if err := w.spill.Append(rec); err != nil {
		utils.Warn("API Key 调用审计应急落盘失败", utils.Err(err))
		return false
	}
	return true
}

// Stop 停止写入器，排空已排队记录后返回；
// 超过 auditDrainTimeout 仍未排空则放弃等待，避免 DB 卡顿拖住关闭流程。
func (w *ApiKeyAuditWriter) Stop() {
	w.once.Do(func() { close(w.done) })
	if !utils.WaitGroupTimeout(&w.wg, auditDrainTimeout) {
		utils.Warn("API Key 调用审计写入器排空超时，放弃等待",
			utils.Int("timeout_seconds", int(auditDrainTimeout/time.Second)))
	}
	_ = w.spill.Close()
}

var (
	defaultAuditMu sync.RWMutex
	defaultAudit   *ApiKeyAuditWriter
)

// InitApiKeyAuditWriter 初始化全局审计写入器（启动阶段调用一次），并回灌上次遗留的应急文件
func InitApiKeyAuditWriter(repo repositories.ApiKeyCallStore, workers, buffer int) *ApiKeyAuditWriter {
	w := NewApiKeyAuditWriter(repo, workers, buffer)
	defaultAuditMu.Lock()
	defaultAudit = w
	defaultAuditMu.Unlock()
	w.replaySpill()
	return w
}

// replaySpill 回灌上次进程遗留的应急审计；失败保留文件，下次启动重试
func (w *ApiKeyAuditWriter) replaySpill() {
	if w == nil || w.spill == nil {
		return
	}
	var (
		batch   []*models.ApiKeyCallLog
		replays int64
	)
	flush := func() error {
		if len(batch) == 0 {
			return nil
		}
		err := w.writeBatch(batch)
		batch = batch[:0]
		return err
	}
	err := w.spill.Drain(func(line []byte) error {
		var rec models.ApiKeyCallLog
		if uerr := json.Unmarshal(line, &rec); uerr != nil {
			utils.Warn("跳过无法解析的应急 API Key 审计", utils.Err(uerr))
			return nil
		}
		replays++
		batch = append(batch, &rec)
		if len(batch) >= auditBatchSize {
			return flush()
		}
		return nil
	})
	if ferr := flush(); ferr != nil && err == nil {
		err = ferr
	}
	if err != nil {
		utils.Warn("回灌应急 API Key 审计失败，文件保留待下次重试", utils.Err(err))
		return
	}
	if replays > 0 {
		utils.Info("已回灌应急 API Key 审计", utils.Int64("count", replays))
	}
}

// StopApiKeyAuditWriter 停止全局审计写入器
func StopApiKeyAuditWriter() {
	defaultAuditMu.RLock()
	w := defaultAudit
	defaultAuditMu.RUnlock()
	if w != nil {
		w.Stop()
	}
}

// SubmitApiKeyCall 向全局写入器提交一条审计记录（未初始化时丢弃，审计可容忍轻微丢失）
func SubmitApiKeyCall(rec *models.ApiKeyCallLog) bool {
	if rec == nil {
		return false
	}
	if rec.CreatedAt.IsZero() {
		rec.CreatedAt = utils.Now()
	}
	if rec.Result == "" {
		rec.Result = models.ApiKeyCallResultSuccess
	}
	defaultAuditMu.RLock()
	w := defaultAudit
	defaultAuditMu.RUnlock()
	if w == nil {
		return false
	}
	return w.Submit(rec)
}

// setApiKeyContext 把成功校验的 API Key 身份写入上下文（供审计中间件读取）
func setApiKeyContext(c *gin.Context, identity *auth.ApiKeyIdentity) {
	if identity == nil {
		return
	}
	c.Set(apiKeyIDContextKey, identity.KeyID)
	c.Set(apiKeyRowIDContextKey, identity.ID)
	c.Set(apiKeyNameContextKey, identity.Name)
}

// noteApiKeyCredential 记录「本次请求携带了某个 Key 凭证」但校验失败：
// 只记录 keyID（公开标识），绝不记录 secret。token 形如 keyID:secret。
func noteApiKeyCredential(c *gin.Context, token, reason string) {
	keyID := token
	if i := strings.IndexByte(token, ':'); i >= 0 {
		keyID = token[:i]
	}
	keyID = strings.TrimSpace(keyID)
	// keyID 固定为 8 位十六进制；格式不符时不写入，避免把任意串当标识落库
	if len(keyID) != 8 {
		return
	}
	if _, err := hex.DecodeString(keyID); err != nil {
		return
	}
	c.Set(apiKeyIDContextKey, keyID)
	if reason != "" {
		c.Set(apiKeyDenyReasonKey, reason)
	}
}

// ApiKeyAuditMiddleware API Key 调用审计中间件。
//
// 必须挂在鉴权闸门之前（用它包裹后续链路），这样鉴权失败（401）与授权失败（403）
// 也能落审计。仅在本次请求确实携带 API Key 凭证时才记录：匿名/JWT 请求不产生审计噪音。
func ApiKeyAuditMiddleware() gin.HandlerFunc {
	return func(c *gin.Context) {
		start := time.Now()
		c.Next()

		v, ok := c.Get(apiKeyIDContextKey)
		if !ok {
			return
		}
		keyID, _ := v.(string)
		if keyID == "" {
			return
		}

		name := ""
		if nv, exists := c.Get(apiKeyNameContextKey); exists {
			name, _ = nv.(string)
		}
		rowID := uint(0)
		if rv, exists := c.Get(apiKeyRowIDContextKey); exists {
			if id, valid := rv.(uint); valid {
				rowID = id
			}
		}
		userID := uint(0)
		if uv, exists := c.Get(userIDContextKey); exists {
			if uid, valid := uv.(uint); valid {
				userID = uid
			}
		}

		status := c.Writer.Status()
		result := models.ApiKeyCallResultSuccess
		reason := ""
		if status >= http.StatusBadRequest {
			result = models.ApiKeyCallResultDenied
			reason = apiKeyDenyReason(c, status)
		}

		SubmitApiKeyCall(&models.ApiKeyCallLog{
			ApiKeyID:   rowID,
			KeyID:      keyID,
			KeyName:    truncateAuditText(name, 128),
			UserID:     userID,
			Method:     c.Request.Method,
			Path:       truncateAuditText(c.Request.URL.Path, 512),
			Query:      truncateAuditText(c.Request.URL.RawQuery, 512),
			ClientIP:   utils.GetRealIP(c.Request),
			StatusCode: status,
			DurationMs: time.Since(start).Milliseconds(),
			Result:     result,
			Reason:     reason,
			RequestID:  auditRequestID(c),
		})
	}
}

// apiKeyDenyReason 生成拒绝原因：优先取鉴权闸门写入的具体原因，其次按状态码归类
func apiKeyDenyReason(c *gin.Context, status int) string {
	if v, ok := c.Get(apiKeyDenyReasonKey); ok {
		if s, valid := v.(string); valid && s != "" {
			return truncateAuditText(s, 255)
		}
	}
	switch status {
	case http.StatusUnauthorized:
		return "鉴权失败"
	case http.StatusForbidden:
		return "权限不足（scope 或允许路径不满足）"
	case http.StatusTooManyRequests:
		return "触发频率限制"
	default:
		return truncateAuditText(fmt.Sprintf("HTTP %d", status), 32)
	}
}

// auditRequestID 取请求 ID（先查上下文，回退响应头）
func auditRequestID(c *gin.Context) string {
	if v, exists := c.Get(string(constants.ContextKeyRequestID)); exists {
		if s, ok := v.(string); ok && s != "" {
			return truncateAuditText(s, 64)
		}
	}
	return truncateAuditText(c.Writer.Header().Get("X-Request-ID"), 64)
}

// truncateAuditText 按字符边界截断文本，避免超长字段撑大索引
func truncateAuditText(s string, max int) string {
	if len(s) <= max {
		return s
	}
	r := []rune(s)
	if len(r) <= max {
		return s
	}
	return string(r[:max])
}
