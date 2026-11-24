package services

import (
	"fuzhan/internal/utils"

	"fuzhan/internal/models"
	"fuzhan/internal/webhook"

	"gorm.io/gorm"
)

// TaskService 系统作业服务
type TaskService struct {
	db *gorm.DB
}

// NewTaskService 创建任务服务
func NewTaskService(db *gorm.DB) *TaskService {
	return &TaskService{db: db}
}

// 任务触发原因
const (
	TriggerTimer   = "timer"   // 定时器触发
	TriggerStartup = "startup" // 启动时触发
	TriggerManual  = "manual"  // 用户手动触发
	TriggerUser    = "user"    // 用户操作（如上传/URL下载）
	TriggerAuto    = "auto"    // 系统自动触发
)

// CreateTask 创建任务记录
func (s *TaskService) CreateTask(taskType, taskName, trigger string) (*models.TaskRecord, error) {
	now := utils.Now()
	task := &models.TaskRecord{
		TaskType:  taskType,
		TaskName:  taskName,
		Trigger:   trigger,
		Status:    string(models.TaskStatusPending),
		Progress:  0,
		StartedAt: &now,
	}
	if err := s.db.Create(task).Error; err != nil {
		return nil, err
	}
	return task, nil
}

// UpdateTaskDetails 更新任务明细（可读文本，完成任务前调用）
func (s *TaskService) UpdateTaskDetails(id uint, details string) error {
	if details == "" || s.db == nil {
		return nil
	}
	return s.db.Model(&models.TaskRecord{}).Where("id = ?", id).Update("details", details).Error
}

// UpdateTaskProgress 更新任务进度
func (s *TaskService) UpdateTaskProgress(id uint, progress int, doneItems, totalItems int64) error {
	updates := map[string]interface{}{
		"progress":    progress,
		"done_items":  doneItems,
		"total_items": totalItems,
	}
	return s.db.Model(&models.TaskRecord{}).Where("id = ?", id).Updates(updates).Error
}

// CompleteTask 完成任务（仅允许从 running/pending 转移，防止覆盖已取消/已完成的任务）
func (s *TaskService) CompleteTask(id uint) error {
	now := utils.Now()
	err := s.db.Model(&models.TaskRecord{}).
		Where("id = ? AND status IN ?", id, []string{
			string(models.TaskStatusPending),
			string(models.TaskStatusRunning),
		}).Updates(map[string]interface{}{
		"status":   string(models.TaskStatusCompleted),
		"progress": 100,
		"ended_at": &now,
	}).Error
	if err == nil {
		s.dispatchTaskEvent(webhook.EventTaskFinished, id, "")
	}
	return err
}

// FailTask 标记任务失败（仅允许从 running/pending 转移）
func (s *TaskService) FailTask(id uint, errMsg string) error {
	now := utils.Now()
	err := s.db.Model(&models.TaskRecord{}).
		Where("id = ? AND status IN ?", id, []string{
			string(models.TaskStatusPending),
			string(models.TaskStatusRunning),
		}).Updates(map[string]interface{}{
		"status":        string(models.TaskStatusFailed),
		"error_message": errMsg,
		"ended_at":      &now,
	}).Error
	if err == nil {
		s.dispatchTaskEvent(webhook.EventTaskFailed, id, errMsg)
	}
	return err
}

// StartTask 标记任务开始运行（仅允许从 pending 转移）
func (s *TaskService) StartTask(id uint) error {
	now := utils.Now()
	err := s.db.Model(&models.TaskRecord{}).
		Where("id = ? AND status = ?", id, string(models.TaskStatusPending)).
		Updates(map[string]interface{}{
			"status":     string(models.TaskStatusRunning),
			"started_at": &now,
		}).Error
	if err == nil {
		s.dispatchTaskEvent(webhook.EventTaskStarted, id, "")
	}
	return err
}

// GetActiveTasks 获取所有活跃任务（运行中或待处理）
func (s *TaskService) GetActiveTasks() ([]models.TaskRecord, error) {
	var tasks []models.TaskRecord
	err := s.db.Where("status IN ?", []string{
		string(models.TaskStatusPending),
		string(models.TaskStatusRunning),
	}).Order("created_at DESC").Find(&tasks).Error
	return tasks, err
}

// GetRecentTasks 获取最近完成的任务历史
func (s *TaskService) GetRecentTasks(limit int) ([]models.TaskRecord, error) {
	var tasks []models.TaskRecord
	err := s.db.Where("status IN ?", []string{
		string(models.TaskStatusCompleted),
		string(models.TaskStatusFailed),
		string(models.TaskStatusCancelled),
	}).Order("ended_at DESC").Limit(limit).Find(&tasks).Error
	return tasks, err
}

// GetTaskByID 获取单个任务详情
func (s *TaskService) GetTaskByID(id uint) (*models.TaskRecord, error) {
	var task models.TaskRecord
	err := s.db.First(&task, id).Error
	if err != nil {
		return nil, err
	}
	return &task, nil
}

// GetTaskHistory 获取任务历史（支持分页和类型过滤）
func (s *TaskService) GetTaskHistory(taskType string, page, pageSize int) ([]models.TaskRecord, int64, error) {
	var tasks []models.TaskRecord
	query := s.db.Model(&models.TaskRecord{})
	if taskType != "" {
		query = query.Where("task_type = ?", taskType)
	}
	var total int64
	query.Count(&total)
	err := query.Order("created_at DESC").Offset((page - 1) * pageSize).Limit(pageSize).Find(&tasks).Error
	return tasks, total, err
}

// CancelTask 取消任务（仅允许从 pending/running 转移，不允许覆盖已终态任务）
func (s *TaskService) CancelTask(id uint) error {
	now := utils.Now()
	err := s.db.Model(&models.TaskRecord{}).
		Where("id = ? AND status IN ?", id, []string{
			string(models.TaskStatusPending),
			string(models.TaskStatusRunning),
		}).Updates(map[string]interface{}{
		"status":   string(models.TaskStatusCancelled),
		"ended_at": &now,
	}).Error
	if err == nil {
		s.dispatchTaskEvent(webhook.EventTaskCanceled, id, "")
	}
	return err
}

// dispatchTaskEvent 派发任务生命周期 Webhook 事件（非阻塞，失败/未启用时静默）。
// 负载为任务记录的关键字段快照；查询失败或已启用但记录被并发删除时降级为仅 ID。
func (s *TaskService) dispatchTaskEvent(eventType string, id uint, extraMsg string) {
	if !webhook.Enabled() {
		return
	}
	payload := map[string]interface{}{"id": id}
	if task, err := s.GetTaskByID(id); err == nil && task != nil {
		payload["task_type"] = task.TaskType
		payload["task_name"] = task.TaskName
		payload["status"] = task.Status
		payload["trigger"] = task.Trigger
		if extraMsg != "" {
			payload["error_message"] = extraMsg
		}
	} else if extraMsg != "" {
		payload["error_message"] = extraMsg
	}
	webhook.Dispatch(eventType, "task", payload)
}

// CleanOldRecords 清理旧任务记录（保留最近N条）
func (s *TaskService) CleanOldRecords(keep int) error {
	// MySQL 5.7 不支持 IN 子查询里的 LIMIT，也不允许 DELETE 的子查询直接引用目标表；
	// 用派生表包裹后三库通用（派生表中的 LIMIT 是允许的）。
	latest := s.db.Model(&models.TaskRecord{}).Select("id").Order("created_at DESC").Limit(keep)
	keepIDs := s.db.Table("(?) AS keep_ids", latest).Select("id")
	return s.db.Where("id NOT IN (?)", keepIDs).Delete(&models.TaskRecord{}).Error
}

// ReconcileInterruptedTasks 启动对账：把进程重启前遗留的 pending/running 任务标记为中断。
// 这些任务在旧进程中被中止，记录会一直冻结在"运行中/待处理"，直到本次启动将它们收尾。
// 应在任务服务创建后、启动任何新任务之前调用一次，避免把新进程的活跃任务误判为遗留。
func (s *TaskService) ReconcileInterruptedTasks() (int64, error) {
	if s.db == nil {
		return 0, nil
	}
	now := utils.Now()
	res := s.db.Model(&models.TaskRecord{}).
		Where("status IN ?", []string{
			string(models.TaskStatusPending),
			string(models.TaskStatusRunning),
		}).
		Updates(map[string]interface{}{
			"status":        string(models.TaskStatusFailed),
			"error_message": "进程重启中断",
			"ended_at":      &now,
		})
	if res.Error != nil {
		utils.Warn("启动对账任务状态失败", utils.Err(res.Error))
		return 0, res.Error
	}
	if res.RowsAffected > 0 {
		utils.Info("启动对账: 标记进程重启中断任务", utils.Int64("count", res.RowsAffected))
	}
	return res.RowsAffected, nil
}
