package main

import (
	"fmt"
	"net/url"
	"strings"
	"time"
)

const (
	collaborativeMaxStations = 50
	collaborativeMaxGroups   = 30
)

type CollaborativeCampaign struct {
	ID               int64
	Slug             string
	ShareToken       string
	Title            string
	Subtitle         string
	Intro            string
	ActivityDate     string
	Deadline         string
	Archived         bool
	IsDefault        bool
	MapEnabled       bool
	Historical       bool
	GroupsOnly       bool
	NoFinale         bool
	FinaleID         int64
	FinaleNo         int
	GroupCount       int
	StationCount     int
	SessionNo        int
	AboutBG          string
	AboutSchool      string
	AboutMethod      string
	AboutSources     string
	AboutGuide       string
	MaxImageMB       int64
	MaxVideoMB       int64
	MaxTextChars     int
	MaxSubmitImages  int
	MaxSubmitVideos  int
	MaxSubmitMB      int64
	MaxPublishImages int
	MaxPublishVideos int
	CreatedAt        string

	StudentCount   int
	SubmittedCount int
	GroupPublished int
	CampAssetCount int
}

func (c CollaborativeCampaign) Editable(now time.Time) bool {
	deadline, err := time.Parse(time.RFC3339, c.Deadline)
	return err == nil && !c.Archived && !now.After(deadline)
}

func (c CollaborativeCampaign) DeadlineLabel() string {
	deadline, err := time.Parse(time.RFC3339, c.Deadline)
	if err != nil {
		return c.Deadline
	}
	return deadline.In(shanghai).Format("2006年01月02日 15:04")
}

func (c CollaborativeCampaign) DeadlineInput() string {
	deadline, err := time.Parse(time.RFC3339, c.Deadline)
	if err != nil {
		return ""
	}
	return deadline.In(shanghai).Format("2006-01-02T15:04:05")
}

func (c CollaborativeCampaign) StatusLabel(now time.Time) string {
	if c.Archived {
		return "已归档"
	}
	if c.Editable(now) {
		return "开放上传"
	}
	return "已截止"
}

type CollaborativeStation struct {
	ID           int64
	CampaignID   int64
	StationNo    int
	HistoryOrder int
	Name         string
	HistTime     string
	Location     string
	MapX         int
	MapY         int
	Story        string
	SourceLabel  string
	SourceURL    string
	TaskSummary  string
	IsFinale     bool
}

func (s CollaborativeStation) DisplayBadge(group *CollaborativeGroup) string {
	if s.IsFinale {
		return fmt.Sprintf("第%d站 · 全营共同终点", s.StationNo)
	}
	if group != nil && s.StationNo == s.HistoryOrder {
		return fmt.Sprintf("第%d站 · %s", s.StationNo, group.Name)
	}
	if group != nil {
		return fmt.Sprintf("路线第%d站 · %s（活动第%d站）", s.HistoryOrder, group.Name, s.StationNo)
	}
	return fmt.Sprintf("第%d站 · 教学站", s.StationNo)
}

type CollaborativeGroup struct {
	ID         int64
	CampaignID int64
	GroupNo    int
	Name       string
	StationID  int64

	StationNo    int
	StationName  string
	HistoryOrder int
	Published    bool
	DraftTitle   string
	StudentCount int
}

type CollaborativeStudent struct {
	ID           int64
	CampaignID   int64
	ClassName    string
	StudentCode  string
	Name         string
	GroupID      int64
	Token        string
	TokenResetAt string
	CreatedAt    string

	GroupNo     int
	GroupName   string
	StationNo   int
	StationName string
	AssetCount  int
}

type CollaborativeAsset struct {
	ID               int64
	CampaignID       int64
	Scope            string
	StudentID        int64
	GroupID          int64
	StationID        int64
	Source           string
	Kind             string
	Title            string
	Body             string
	Filename         string
	PreviewFilename  string
	OriginalName     string
	MimeType         string
	SizeBytes        int64
	BatchID          string
	RequestID        string
	ContentHash      string
	DeletedByStudent bool
	CreatedAt        string

	StudentName string
	ClassName   string
	StudentCode string
	GroupNo     int
	GroupName   string
	StationNo   int
	StationName string
	IsPublished bool
}

func (a CollaborativeAsset) SourceLabel() string {
	switch a.Source {
	case "student":
		return "学生上传"
	case "teacher_for_student":
		return "教师代传"
	case "teacher_group":
		return "小组上传"
	case "teacher_camp":
		return "全营上传"
	default:
		return a.Source
	}
}

func (a CollaborativeAsset) KindLabel() string {
	switch a.Kind {
	case "image":
		return "图片"
	case "video":
		return "视频"
	case "note":
		return "文字感想"
	case "doc":
		return "Word文档"
	default:
		return a.Kind
	}
}

type CollaborativeDraftItem struct {
	AssetID int64  `json:"asset_id"`
	Role    string `json:"role"`
	Caption string `json:"caption"`
}

type CollaborativeShowcase struct {
	ID                 int64
	CampaignID         int64
	Scope              string
	GroupID            int64
	StationID          int64
	DraftTitle         string
	DraftSummary       string
	DraftProcess       string
	DraftReflection    string
	DraftCoverAssetID  int64
	DraftItemsJSON     string
	DraftVersion       int64
	PublishedVersionID int64
	UpdatedAt          string

	StationNo   int
	StationName string
	GroupNo     int
	GroupName   string
	IsFinale    bool
	GroupsOnly  bool
}

type CollaborativePublishVersion struct {
	ID             int64
	CampaignID     int64
	ShowcaseID     int64
	VersionNo      int
	Title          string
	Summary        string
	ProcessNote    string
	ReflectionNote string
	CoverPublicID  string
	PublishedAt    string
	WithdrawnAt    string
	Items          []CollaborativePublishItem
}

type CollaborativePublishItem struct {
	ID              int64
	VersionID       int64
	CampaignID      int64
	SourceAssetID   int64
	PublicID        string
	Role            string
	Kind            string
	Title           string
	Body            string
	Caption         string
	Filename        string
	PreviewFilename string
	OriginalName    string
	MimeType        string
	SortOrder       int
}

func validHTTPURL(raw string) bool {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return true
	}
	u, err := url.Parse(raw)
	return err == nil && (u.Scheme == "http" || u.Scheme == "https") && u.Host != ""
}

func validShowcaseRole(role string) string {
	switch role {
	case "big_map", "group_photo", "greeting_card":
		return role
	default:
		return "gallery"
	}
}
