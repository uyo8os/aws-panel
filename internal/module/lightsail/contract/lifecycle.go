package contract

import "time"

type LifecycleAction string

const (
	StartInstance     LifecycleAction = "start"
	StopInstance      LifecycleAction = "stop"
	RebootInstance    LifecycleAction = "reboot"
	TerminateInstance LifecycleAction = "terminate"
)

func (a LifecycleAction) Label() string {
	switch a {
	case StartInstance:
		return "启动"
	case StopInstance:
		return "停止"
	case RebootInstance:
		return "重启"
	case TerminateInstance:
		return "终止实例"
	default:
		return ""
	}
}

func (a LifecycleAction) Allowed(state string) bool {
	switch a {
	case StartInstance:
		return state == "stopped"
	case StopInstance, RebootInstance:
		return state == "running"
	case TerminateInstance:
		return state == "running" || state == "stopped"
	default:
		return false
	}
}

type LifecycleRequest struct {
	ConnectionID string          `json:"connection_id"`
	Region       string          `json:"region"`
	Name         string          `json:"instance_name"`
	ARN          string          `json:"instance_arn"`
	Action       LifecycleAction `json:"action" enums:"start,stop,reboot,terminate"`
}

type LifecyclePreview struct {
	ID           string           `json:"id"`
	Target       LifecycleRequest `json:"target"`
	AWSAccountID string           `json:"aws_account_id"`
	State        string           `json:"state"`
	ExpiresAt    time.Time        `json:"expires_at"`
	CanSubmit    bool             `json:"can_submit"`
}

var (
	ErrLifecycleInput   = &Error{"INVALID_INPUT", "Lightsail 实例或操作参数不正确"}
	ErrInstanceNotFound = &Error{"NOT_FOUND", "找不到该 Lightsail 实例，请同步资源后重试"}
	ErrInstanceChanged  = &Error{"CONFLICT", "实例身份已变化，请同步资源后重新预览"}
	ErrInstanceState    = &Error{"CONFLICT", "实例当前状态不支持该操作，请同步资源后重新预览"}
)
