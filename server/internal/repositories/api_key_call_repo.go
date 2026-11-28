package repositories

import (
	"time"

	"fuzhan/internal/models"
	"gorm.io/gorm"
)

// ApiKeyCallFilter API Key 调用审计列表过滤条件（全部按 AND 组合，空字段不参与过滤）
type ApiKeyCallFilter struct {
	KeyID    string
	UserID   uint
	Result   string // success / denied
	ClientIP string
	Method   string
	Q        string    // 关键字：命中 path / reason
	From     time.Time // 开始时间（含）
	To       time.Time // 结束时间（不含）
}

// ApiKeyCallStore API Key 调用审计存储接口
type ApiKeyCallStore interface {
	CreateBatch(logs []*models.ApiKeyCallLog) error
	List(filter ApiKeyCallFilter, page, pageSize int) ([]models.ApiKeyCallLog, int64, error)
	// PurgeBefore 删除 created_at 早于 before 的记录，返回删除条数（保留期清理）
	PurgeBefore(before time.Time) (int64, error)
}

// ApiKeyCallRepository 基于 GORM 的 API Key 调用审计仓库
type ApiKeyCallRepository struct {
	db *gorm.DB
}

// NewApiKeyCallRepository 创建 API Key 调用审计仓库
func NewApiKeyCallRepository(db *gorm.DB) *ApiKeyCallRepository {
	return &ApiKeyCallRepository{db: db}
}

// CreateBatch 批量写入调用审计（单事务分片提交，降低逐条 insert 的写放大）
func (r *ApiKeyCallRepository) CreateBatch(logs []*models.ApiKeyCallLog) error {
	if len(logs) == 0 {
		return nil
	}
	now := time.Now().UTC()
	for i := range logs {
		if logs[i].CreatedAt.IsZero() {
			logs[i].CreatedAt = now
		}
	}
	return r.db.CreateInBatches(logs, 200).Error
}

func (r *ApiKeyCallRepository) applyFilter(q *gorm.DB, f ApiKeyCallFilter) *gorm.DB {
	if f.KeyID != "" {
		q = q.Where("key_id = ?", f.KeyID)
	}
	if f.UserID > 0 {
		q = q.Where("user_id = ?", f.UserID)
	}
	if f.Result != "" {
		q = q.Where("result = ?", f.Result)
	}
	if f.ClientIP != "" {
		q = q.Where("client_ip = ?", f.ClientIP)
	}
	if f.Method != "" {
		q = q.Where("method = ?", f.Method)
	}
	if !f.From.IsZero() {
		q = q.Where("created_at >= ?", f.From)
	}
	if !f.To.IsZero() {
		q = q.Where("created_at < ?", f.To)
	}
	if f.Q != "" {
		kw := "%" + f.Q + "%"
		q = q.Where("(path LIKE ? OR reason LIKE ? OR key_name LIKE ?)", kw, kw, kw)
	}
	return q
}

// List 分页查询调用审计（按时间倒序）
func (r *ApiKeyCallRepository) List(filter ApiKeyCallFilter, page, pageSize int) ([]models.ApiKeyCallLog, int64, error) {
	if page < 1 {
		page = 1
	}
	if pageSize < 1 || pageSize > 100 {
		pageSize = 20
	}

	var total int64
	if err := r.applyFilter(r.db.Model(&models.ApiKeyCallLog{}), filter).Count(&total).Error; err != nil {
		return nil, 0, err
	}

	list := make([]models.ApiKeyCallLog, 0, pageSize)
	err := r.applyFilter(r.db.Model(&models.ApiKeyCallLog{}), filter).
		Order("created_at DESC, id DESC").
		Offset((page - 1) * pageSize).
		Limit(pageSize).
		Find(&list).Error
	return list, total, err
}

// PurgeBefore 删除保留期之外的审计记录
func (r *ApiKeyCallRepository) PurgeBefore(before time.Time) (int64, error) {
	res := r.db.Where("created_at < ?", before).Delete(&models.ApiKeyCallLog{})
	return res.RowsAffected, res.Error
}
