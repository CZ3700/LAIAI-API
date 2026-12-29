package playground

import "time"

// Asset maps playground_2026_assets (unified user uploads and generated works).
type Asset struct {
	ID              uint64    `gorm:"primaryKey;column:id" json:"id"`
	OrgID           uint64    `gorm:"column:org_id" json:"org_id"`
	UserID          uint64    `gorm:"column:user_id" json:"user_id"`
	UID             string    `gorm:"column:uid" json:"uid"`
	SourceType      string    `gorm:"column:source_type" json:"source_type"` // upload | work
	MediaType       string    `gorm:"column:media_type" json:"media_type"`   // image | video | audio
	Status          string    `gorm:"column:status" json:"status"`           // pending | done | error
	FileName        string    `gorm:"column:file_name" json:"file_name"`
	FileSize        int64     `gorm:"column:file_size" json:"file_size"`
	FileURL         string    `gorm:"column:file_url" json:"file_url"`
	ObjectKey       string    `gorm:"column:object_key" json:"object_key"`
	ThumbnailURL    string    `gorm:"column:thumbnail_url" json:"thumbnail_url"`
	Prompt          string    `gorm:"column:prompt" json:"prompt"`
	ModelMid        string    `gorm:"column:model_mid" json:"model_mid"`
	ModelName       string    `gorm:"column:model_name" json:"model_name"`
	ParamValues     string    `gorm:"column:param_values" json:"param_values"`
	AspectRatio     string    `gorm:"column:aspect_ratio" json:"aspect_ratio"`
	Resolution      string    `gorm:"column:resolution" json:"resolution"`
	DurationSeconds float64   `gorm:"column:duration_seconds" json:"duration_seconds"`
	Width           int       `gorm:"column:width" json:"width"`
	Height          int       `gorm:"column:height" json:"height"`
	UpstreamTaskID  string    `gorm:"column:upstream_task_id" json:"upstream_task_id"`
	SysLogID        string    `gorm:"column:sys_log_id" json:"sys_log_id"`
	BatchID         string    `gorm:"column:batch_id" json:"batch_id"`
	ErrorMessage    string    `gorm:"column:error_message" json:"error_message"`
	FileHash        string    `gorm:"column:file_hash" json:"file_hash"`
	IsDeleted       int8      `gorm:"column:is_deleted" json:"is_deleted"`
	CreatedAt       time.Time `gorm:"column:created_at" json:"created_at"`
	UpdatedAt       time.Time `gorm:"column:updated_at" json:"updated_at"`
}

func (Asset) TableName() string { return "playground_2026_assets" }

// AssetView enriches Asset with computed favorite and album membership metadata.
type AssetView struct {
	Asset
	IsFavorite bool     `json:"is_favorite"`
	AlbumIDs   []uint64 `json:"album_ids"`
}

// Album maps playground_2026_albums (system favorites + custom user albums).
type Album struct {
	ID        uint64    `gorm:"primaryKey;column:id" json:"id"`
	OrgID     uint64    `gorm:"column:org_id" json:"org_id"`
	UserID    uint64    `gorm:"column:user_id" json:"user_id"`
	Name      string    `gorm:"column:name" json:"name"`
	Kind      string    `gorm:"column:kind" json:"kind"` // favorites | custom
	IsSystem  int8      `gorm:"column:is_system" json:"is_system"`
	SortOrder int       `gorm:"column:sort_order" json:"sort_order"`
	CreatedAt time.Time `gorm:"column:created_at" json:"created_at"`
	UpdatedAt time.Time `gorm:"column:updated_at" json:"updated_at"`
}

func (Album) TableName() string { return "playground_2026_albums" }

// AlbumView includes item count for sidebar and picker badges.
type AlbumView struct {
	Album
	ItemCount int64 `json:"item_count"`
}

// AlbumItem maps playground_2026_album_items.
type AlbumItem struct {
	AlbumID   uint64    `gorm:"primaryKey;column:album_id" json:"album_id"`
	AssetID   uint64    `gorm:"primaryKey;column:asset_id" json:"asset_id"`
	UserID    uint64    `gorm:"column:user_id" json:"user_id"`
	CreatedAt time.Time `gorm:"column:created_at" json:"created_at"`
}

func (AlbumItem) TableName() string { return "playground_2026_album_items" }

// Conversation maps playground_2026_conversations.
type Conversation struct {
	ID        string    `gorm:"primaryKey;column:id" json:"id"`
	OrgID     uint64    `gorm:"column:org_id" json:"org_id"`
	UserID    uint64    `gorm:"column:user_id" json:"user_id"`
	Title     string    `gorm:"column:title" json:"title"`
	ModelMid  string    `gorm:"column:model_mid" json:"model_mid"`
	SkillID   string    `gorm:"column:skill_id" json:"skill_id"`
	CreatedAt time.Time `gorm:"column:created_at" json:"created_at"`
	UpdatedAt time.Time `gorm:"column:updated_at" json:"updated_at"`
}

func (Conversation) TableName() string { return "playground_2026_conversations" }

// ConversationMessage maps playground_2026_conversation_messages.
type ConversationMessage struct {
	ID               string    `gorm:"primaryKey;column:id" json:"id"`
	ConversationID   string    `gorm:"column:conversation_id" json:"conversation_id"`
	UserID           uint64    `gorm:"column:user_id" json:"user_id"`
	Role             string    `gorm:"column:role" json:"role"`
	Content          string    `gorm:"column:content" json:"content"`
	ReasoningContent string    `gorm:"column:reasoning_content" json:"reasoning_content"`
	Parts            string    `gorm:"column:parts" json:"parts"`
	UsageJSON        string    `gorm:"column:usage_json" json:"usage_json"`
	CreatedAt        time.Time `gorm:"column:created_at" json:"created_at"`
}

func (ConversationMessage) TableName() string { return "playground_2026_conversation_messages" }

// UserPref maps playground_2026_user_prefs.
type UserPref struct {
	UserID    uint64    `gorm:"primaryKey;column:user_id" json:"user_id"`
	OrgID     uint64    `gorm:"column:org_id" json:"org_id"`
	PrefsJSON string    `gorm:"column:prefs_json" json:"prefs_json"`
	UpdatedAt time.Time `gorm:"column:updated_at" json:"updated_at"`
}

func (UserPref) TableName() string { return "playground_2026_user_prefs" }

// UserModelConfig maps playground_2026_user_model_configs.
type UserModelConfig struct {
	ID          uint64    `gorm:"primaryKey;column:id" json:"id"`
	UserID      uint64    `gorm:"column:user_id" json:"user_id"`
	ModelMid    string    `gorm:"column:model_mid" json:"model_mid"`
	ParamValues string    `gorm:"column:param_values" json:"param_values"`
	IsLocked    int8      `gorm:"column:is_locked" json:"is_locked"`
	CreatedAt   time.Time `gorm:"column:created_at" json:"created_at"`
	UpdatedAt   time.Time `gorm:"column:updated_at" json:"updated_at"`
}

func (UserModelConfig) TableName() string { return "playground_2026_user_model_configs" }

// SpaceGrant maps playground_2026_space_grants.
type SpaceGrant struct {
	ID         uint64    `gorm:"primaryKey;column:id" json:"id"`
	UserID     uint64    `gorm:"column:user_id" json:"user_id"`
	QuotaBytes int64     `gorm:"column:quota_bytes" json:"quota_bytes"`
	Remark     string    `gorm:"column:remark" json:"remark"`
	CreatedAt  time.Time `gorm:"column:created_at" json:"created_at"`
	UpdatedAt  time.Time `gorm:"column:updated_at" json:"updated_at"`
}

func (SpaceGrant) TableName() string { return "playground_2026_space_grants" }

// SkillCategory maps playground_2026_skill_categories (pre-created for M2).
type SkillCategory struct {
	ID        string    `gorm:"primaryKey;column:id" json:"id"`
	Name      string    `gorm:"column:name" json:"name"`
	NameEn    string    `gorm:"column:name_en" json:"name_en"`
	SortOrder int       `gorm:"column:sort_order" json:"sort_order"`
	IsSystem  int8      `gorm:"column:is_system" json:"is_system"`
	CreatedAt time.Time `gorm:"column:created_at" json:"created_at"`
	UpdatedAt time.Time `gorm:"column:updated_at" json:"updated_at"`
}

func (SkillCategory) TableName() string { return "playground_2026_skill_categories" }

// Skill maps playground_2026_skills (pre-created for M2).
type Skill struct {
	ID           string    `gorm:"primaryKey;column:id" json:"id"`
	UserID       *uint64   `gorm:"column:user_id" json:"user_id"`
	Slug         string    `gorm:"column:slug" json:"slug"`
	Name         string    `gorm:"column:name" json:"name"`
	Description  string    `gorm:"column:description" json:"description"`
	BodyMD       string    `gorm:"column:body_md" json:"body_md"`
	AppliesTo    string    `gorm:"column:applies_to" json:"applies_to"`
	TriggerWords string    `gorm:"column:trigger_words" json:"trigger_words"`
	Source       string    `gorm:"column:source" json:"source"`
	Enabled      int8      `gorm:"column:enabled" json:"enabled"`
	CreatedAt    time.Time `gorm:"column:created_at" json:"created_at"`
	UpdatedAt    time.Time `gorm:"column:updated_at" json:"updated_at"`
}

func (Skill) TableName() string { return "playground_2026_skills" }

// Workflow maps playground_2026_workflows (pre-created for M3).
type Workflow struct {
	ID          uint64    `gorm:"primaryKey;column:id" json:"id"`
	OrgID       uint64    `gorm:"column:org_id" json:"org_id"`
	UserID      uint64    `gorm:"column:user_id" json:"user_id"`
	UID         string    `gorm:"column:uid" json:"uid"`
	Name        string    `gorm:"column:name" json:"name"`
	Description string    `gorm:"column:description" json:"description"`
	CoverURL    string    `gorm:"column:cover_url" json:"cover_url"`
	CanvasData  string    `gorm:"column:canvas_data" json:"canvas_data"`
	IsDeleted   int8      `gorm:"column:is_deleted" json:"is_deleted"`
	IsPinned    int8      `gorm:"column:is_pinned" json:"is_pinned"`
	CreatedAt   time.Time `gorm:"column:created_at" json:"created_at"`
	UpdatedAt   time.Time `gorm:"column:updated_at" json:"updated_at"`
}

func (Workflow) TableName() string { return "playground_2026_workflows" }

// WorkflowAsset maps playground_2026_workflow_assets (many-to-many link between workflows and assets).
type WorkflowAsset struct {
	WorkflowID uint64    `gorm:"primaryKey;column:workflow_id" json:"workflow_id"`
	AssetID    uint64    `gorm:"primaryKey;column:asset_id" json:"asset_id"`
	UserID     uint64    `gorm:"column:user_id" json:"user_id"`
	CreatedAt  time.Time `gorm:"column:created_at" json:"created_at"`
}

func (WorkflowAsset) TableName() string { return "playground_2026_workflow_assets" }

// WorkflowView enriches Workflow with computed graph and linked-asset counts.
type WorkflowView struct {
	Workflow
	NodeCount  int   `json:"node_count"`
	EdgeCount  int   `json:"edge_count"`
	AssetCount int64 `json:"asset_count"`
}
