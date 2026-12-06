package contract

type ScheduleRef struct {
	ID      string `json:"id"`
	Version int64  `json:"version"`
}

// TrafficProtection identifies the schedule and completed sync authorizing a stop.
type TrafficProtection struct {
	Schedule   ScheduleRef `json:"schedule"`
	SyncStepID string      `json:"sync_step_id"`
	Month      string      `json:"month"`
	Percent    int         `json:"percent"`
}

var ErrProtectionInactive = &Error{"TRAFFIC_PROTECTION_INACTIVE", "防超额规则已变更或没有当前账月的有效流量数据"}
