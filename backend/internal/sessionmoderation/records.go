package sessionmoderation

import (
	"context"
	"database/sql"
	"errors"
	"strings"
	"sync"
	"time"

	"github.com/Wei-Shaw/sub2api/internal/sessionmoderation/input"
	"gorm.io/driver/mysql"
	"gorm.io/driver/postgres"
	"gorm.io/driver/sqlite"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
	"gorm.io/gorm/logger"
	_ "modernc.org/sqlite"
)

type Record struct {
	ID              int64  `json:"id" gorm:"primaryKey"`
	CreatedAt       int64  `json:"created_at" gorm:"index;autoCreateTime:false"`
	UserID          int64  `json:"user_id" gorm:"index"`
	Username        string `json:"username"`
	TokenID         int64  `json:"token_id"`
	TokenName       string `json:"token_name"`
	UsingGroup      string `json:"using_group"`
	SessionKey      string `json:"session_key" gorm:"size:96;index"`
	ModelName       string `json:"model_name"`
	RequestPath     string `json:"request_path"`
	RequestID       string `json:"request_id"`
	Verdict         string `json:"verdict" gorm:"size:32;index"`
	Category        string `json:"category"`
	Severity        string `json:"severity"`
	Reason          string `json:"reason" gorm:"type:text"`
	Action          string `json:"action"`
	ViolationCount  int64  `json:"violation_count"`
	ObserveOnly     bool   `json:"observe_only" gorm:"index"`
	Excerpt         string `json:"excerpt" gorm:"type:text"`
	ModeratorModel  string `json:"moderator_model"`
	Hits            int64  `json:"hits" gorm:"default:1"`
	Sessions        int64  `json:"sessions" gorm:"default:1"`
	LastSeenAt      int64  `json:"last_seen_at" gorm:"index"`
	SessionBlocked  bool   `json:"session_blocked" gorm:"-"`
	SessionReleased bool   `json:"session_released,omitempty" gorm:"-"`
	BlockedUntilMS  int64  `json:"blocked_until_ms,omitempty" gorm:"-"`
}

func (Record) TableName() string { return "session_moderation_records" }

type recordSession struct {
	RecordID   int64  `gorm:"primaryKey;autoIncrement:false"`
	SessionKey string `gorm:"size:96;primaryKey"`
}

func (recordSession) TableName() string { return "session_moderation_record_sessions" }

type recordMerge struct {
	Key      string `gorm:"size:160;primaryKey"`
	RecordID int64
}

func (recordMerge) TableName() string { return "session_moderation_record_merges" }

type recordStore struct {
	db *gorm.DB
	mu sync.Mutex
}

func openRecords(ctx context.Context, cfg Config, defaultDSN string) (*recordStore, error) {
	var dialector gorm.Dialector
	var sqliteDB *sql.DB
	switch cfg.DatabaseDriver {
	case "mysql":
		dialector = mysql.New(mysql.Config{DSN: cfg.DatabaseDSN, SkipInitializeWithVersion: true})
	case "postgres":
		dialector = postgres.Open(cfg.DatabaseDSN)
	default:
		dsn := cfg.DatabaseDSN
		if dsn == "" {
			dsn = defaultDSN
		}
		var err error
		sqliteDB, err = sql.Open("sqlite", dsn)
		if err != nil {
			return nil, errors.New("could not open SQLite moderation database")
		}
		sqliteDB.SetMaxOpenConns(1)
		dialector = sqlite.Dialector{Conn: sqliteDB}
	}
	db, err := gorm.Open(dialector, &gorm.Config{DisableAutomaticPing: true, Logger: logger.Default.LogMode(logger.Silent)})
	if err != nil {
		if sqliteDB != nil {
			_ = sqliteDB.Close()
		}
		return nil, errors.New("could not connect to moderation database")
	}
	store := &recordStore{db: db}
	if err := db.WithContext(ctx).AutoMigrate(&Record{}, &recordSession{}, &recordMerge{}); err != nil {
		store.close()
		return nil, errors.New("could not migrate moderation database")
	}
	if err := db.WithContext(ctx).Model(&Record{}).Where("last_seen_at IS NULL OR last_seen_at = ?", 0).UpdateColumn("last_seen_at", gorm.Expr("created_at")).Error; err != nil {
		store.close()
		return nil, errors.New("could not backfill moderation records")
	}
	return store, nil
}

func (s *recordStore) close() {
	if db, err := s.db.DB(); err == nil {
		_ = db.Close()
	}
}

func (s *recordStore) save(ctx context.Context, record Record, blocked bool, mergeKey string) error {
	for _, text := range []*string{&record.Username, &record.TokenName, &record.UsingGroup, &record.SessionKey, &record.ModelName, &record.RequestPath, &record.RequestID, &record.Verdict, &record.Category, &record.Severity, &record.Reason, &record.Action, &record.Excerpt, &record.ModeratorModel} {
		*text = strings.ReplaceAll(strings.ToValidUTF8(*text, "�"), "\x00", "")
	}
	record.Excerpt = input.Limit(record.Excerpt, 4000)
	record.CreatedAt, record.Hits, record.Sessions = record.LastSeenAt, 1, 1
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		if blocked {
			return tx.Create(&record).Error
		}
		merge := recordMerge{Key: mergeKey}
		if err := tx.Clauses(clause.OnConflict{DoNothing: true}).Create(&merge).Error; err != nil {
			return err
		}
		if err := tx.Clauses(clause.Locking{Strength: "UPDATE"}).Where(&recordMerge{Key: mergeKey}).Take(&merge).Error; err != nil {
			return err
		}
		var previous Record
		err := tx.Take(&previous, "id = ? AND created_at > ?", merge.RecordID, record.LastSeenAt-3600).Error
		if errors.Is(err, gorm.ErrRecordNotFound) {
			if err := tx.Create(&record).Error; err != nil {
				return err
			}
			if err := tx.Model(&merge).UpdateColumn("record_id", record.ID).Error; err != nil {
				return err
			}
			return tx.Create(&recordSession{RecordID: record.ID, SessionKey: record.SessionKey}).Error
		}
		if err != nil {
			return err
		}
		inserted := tx.Clauses(clause.OnConflict{DoNothing: true}).Create(&recordSession{RecordID: previous.ID, SessionKey: record.SessionKey})
		if inserted.Error != nil {
			return inserted.Error
		}
		record.ID, record.CreatedAt = previous.ID, previous.CreatedAt
		record.Hits, record.Sessions = previous.Hits+1, previous.Sessions+inserted.RowsAffected
		if previous.LastSeenAt > record.LastSeenAt {
			return tx.Model(&previous).Updates(map[string]any{"hits": record.Hits, "sessions": record.Sessions}).Error
		}
		return tx.Select("*").Updates(&record).Error
	})
}

type Filter struct {
	UserID     int64  `json:"user_id"`
	SessionKey string `json:"session_key"`
	Category   string `json:"category"`
	Action     string `json:"action"`
	Severity   string `json:"severity"`
	From       int64  `json:"from"`
	To         int64  `json:"to"`
	Page       int    `json:"page"`
	PageSize   int    `json:"page_size"`
}

type RecordPage struct {
	Items []Record `json:"items"`
	Total int64    `json:"total"`
}

func (s *recordStore) list(ctx context.Context, filter Filter, root, excerpts bool) (RecordPage, error) {
	query := s.db.WithContext(ctx).Model(&Record{})
	if !root {
		query = query.Where("observe_only = ?", false)
	}
	if filter.UserID > 0 {
		query = query.Where("user_id = ?", filter.UserID)
	}
	if filter.From > 0 {
		query = query.Where("last_seen_at >= ?", filter.From)
	}
	if filter.To > 0 {
		query = query.Where("last_seen_at <= ?", filter.To)
	}
	if filter.SessionKey != "" {
		query = query.Where("(session_key = ? OR id IN (?))", filter.SessionKey, s.db.Model(&recordSession{}).Select("record_id").Where("session_key = ?", filter.SessionKey))
	}
	if filter.Category != "" {
		category := strings.ToLower(strings.TrimSpace(filter.Category))
		aliases := []string{category}
		if label, ok := categoryNames[category]; ok {
			aliases = append(aliases, label)
		}
		for alias, key := range categoryAliases {
			if key == category {
				aliases = append(aliases, alias)
			}
		}
		query = query.Where("LOWER(category) IN ?", aliases)
	}
	if filter.Action != "" {
		query = query.Where("action = ?", filter.Action)
	}
	if filter.Severity != "" {
		query = query.Where("severity = ?", filter.Severity)
	}
	result := RecordPage{Items: []Record{}}
	if err := query.Count(&result.Total).Error; err != nil {
		return result, err
	}
	if !excerpts {
		query = query.Omit("Excerpt")
	}
	page, size := min(max(filter.Page, 1), 100_000), min(max(filter.PageSize, 1), 100)
	err := query.Order("last_seen_at DESC, id DESC").Offset((page - 1) * size).Limit(size).Find(&result.Items).Error
	return result, err
}

type UserCategoryCount struct {
	UserID   int64  `json:"user_id"`
	Category string `json:"category"`
	Hits     int64  `json:"hits"`
}

func (s *recordStore) users(ctx context.Context, root bool) ([]UserCategoryCount, error) {
	query := s.db.WithContext(ctx).Model(&Record{})
	if !root {
		query = query.Where("observe_only = ?", false)
	}
	items := []UserCategoryCount{}
	err := query.Select("user_id, category, SUM(hits) AS hits").Group("user_id, category").Order("hits DESC, user_id, category").Limit(1000).Scan(&items).Error
	return items, err
}

func (s *recordStore) retain(ctx context.Context, since time.Time) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		old := tx.Model(&Record{}).Select("id").Where("last_seen_at < ?", since.Unix())
		if err := tx.Where("record_id IN (?)", old).Delete(&recordMerge{}).Error; err != nil {
			return err
		}
		if err := tx.Where("record_id IN (?)", old).Delete(&recordSession{}).Error; err != nil {
			return err
		}
		return tx.Where("last_seen_at < ?", since.Unix()).Delete(&Record{}).Error
	})
}
