package index

import (
	"context"
	"sync"
	"time"

	"fuzhan/internal/models"
	"fuzhan/internal/storage"
	"gorm.io/gorm"
)

// Service 文件索引服务
// 提供文件索引的 CRUD、全量扫描、增量同步、一致性校验、哈希计算等能力。
// 作为组合 facade, 内部协调 Scanner/Syncer/ConsistencyChecker/HashWorker。
type Service struct {
	db         *gorm.DB
	rootNames  map[string]string
	storages   map[string]storage.Storage
	scanner    *Scanner
	syncer     *Syncer
	checker    *ConsistencyChecker
	hashWorker *HashWorker

	// 任务记录服务（可选，用于记录扫描/哈希等任务到 task_records 表）
	taskService TaskRecorder

	// 定时扫描
	mu           sync.Mutex
	timerStopCh  chan struct{}
	timerRunning bool
	lastScanEnd  time.Time // 上次扫描完成时间
	currentScope ScanScope // 当前正在扫描的 scope

	// 文件监听
	watcher *Watcher

	// 最近同步的文件记录（key: rootName:relPath，用于防止 watcher 重复处理上传文件）
	recentlySynced map[string]time.Time
	recentlyMu     sync.Mutex
	recentlyStopCh chan struct{}

	// 上传中的目标路径（key: rootName:relPath，值为引用计数）
	// watcher 在登记有效期内忽略该路径的 Remove 事件：覆盖上传用 os.Rename 替换目标时，
	// Windows 会先上报目标路径的 Remove，再上报 Rename，按 Remove 软删会误删刚写入的索引。
	uploadTargets   map[string]int
	uploadTargetsMu sync.Mutex

	// 进程生命周期上下文：关闭/热重启时取消，使全量扫描、哈希计算等后台长任务及时退出。
	lifecycleMu  sync.RWMutex
	lifecycleCtx context.Context
}

// SetLifecycleContext 注入进程生命周期上下文（由主循环在启动 worker 前设置）。
// 未注入时后台任务退化为 Background 语义（与旧行为一致）。
func (s *Service) SetLifecycleContext(ctx context.Context) {
	if ctx == nil {
		return
	}
	s.lifecycleMu.Lock()
	s.lifecycleCtx = ctx
	s.lifecycleMu.Unlock()
}

// lifecycleContext 返回进程生命周期上下文。
func (s *Service) lifecycleContext() context.Context {
	s.lifecycleMu.RLock()
	defer s.lifecycleMu.RUnlock()
	if s.lifecycleCtx == nil {
		return context.Background()
	}
	return s.lifecycleCtx
}

// TaskRecorder 任务记录接口（解耦 index 包对 services 包的依赖）
type TaskRecorder interface {
	CreateTask(taskType, taskName, trigger string) (*models.TaskRecord, error)
	StartTask(id uint) error
	UpdateTaskProgress(id uint, progress int, doneItems, totalItems int64) error
	UpdateTaskDetails(id uint, details string) error
	CompleteTask(id uint) error
	FailTask(id uint, errMsg string) error
}

// SetTaskService 注入任务记录服务
func (s *Service) SetTaskService(ts TaskRecorder) {
	s.taskService = ts
	s.scanner.taskService = ts
	s.hashWorker.taskService = ts
}

// SetStorages 注入公开多根目录的存储后端映射（rootName → Storage）。
// 本地后端可不注入（保持 rootNames 物理路径语义）；远端后端须注入，
// 使扫描/哈希/一致性校验/增量同步通过 Storage 接口（List/Stat/Open）访问。
func (s *Service) SetStorages(storages map[string]storage.Storage) {
	s.storages = storages
	if s.scanner != nil {
		s.scanner.SetStorages(storages)
	}
	if s.syncer != nil {
		s.syncer.SetStorages(storages)
	}
	if s.checker != nil {
		s.checker.SetStorages(storages)
	}
	if s.hashWorker != nil {
		s.hashWorker.SetStorages(storages)
	}
}

// SetFileIndexNotifier 注入文件名检索索引变更通知器（可选）。
// 文件增/删/移动时增量同步检索索引，保证搜索联想与拼写纠错与索引表一致。
func (s *Service) SetFileIndexNotifier(n FileIndexNotifier) {
	s.syncer.SetFileIndexNotifier(n)
}

// NewService 创建索引服务
func NewService(db *gorm.DB, rootNames map[string]string) *Service {
	s := &Service{
		db:             db,
		rootNames:      rootNames,
		scanner:        NewScanner(db, rootNames),
		syncer:         NewSyncer(db, rootNames),
		checker:        NewConsistencyChecker(db, rootNames),
		hashWorker:     NewHashWorker(db, rootNames),
		recentlySynced: make(map[string]time.Time),
		recentlyStopCh: make(chan struct{}),
		uploadTargets:  make(map[string]int),
	}
	// 启动最近同步记录清理协程
	go s.cleanupRecentlySynced()
	return s
}
