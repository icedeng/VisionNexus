package lalmax

// ResCode 保留外部服务公布的响应码值。
type ResCode int64

const (
	CodeSuccess      ResCode = 10000
	CodeInvalidParam ResCode = 10001
	CodeServerBusy   ResCode = 10002

	CodeGroupNotFound      ResCode = 11001
	CodeSessionNotFound    ResCode = 11002
	CodeStartRelayPullFail ResCode = 11003
	CodeStartRelayPushFail ResCode = 11004
	CodeStopRelayPushFail  ResCode = 11005

	CodeGbObServerNotFound    ResCode = 12001
	CodeDeviceNotRegister     ResCode = 12002
	CodeDevicePlayError       ResCode = 12003
	CodeDeviceStopError       ResCode = 12004
	CodeDevicePtzError        ResCode = 12005
	CodeDeviceTalkError       ResCode = 12006
	CodeDeviceRecordListError ResCode = 12007

	CodeGetRoomParticipantFail  ResCode = 13001
	CodeConnectRoomFail         ResCode = 13002
	CodeListRoomParticipantFail ResCode = 13003
	CodeParticipantExist        ResCode = 13004
	CodeParticipantNotFound     ResCode = 13005
	CodeStartRoomPublishFail    ResCode = 13006
	CodeStopRoomPublishFail     ResCode = 13007

	CodeOnvifObServerNotFound       ResCode = 14001
	CodeOnvifDiscoverDeviceListFail ResCode = 14002
	CodeOnvifGetRtspPlayInfoFail    ResCode = 14003
	CodeOnvifGetSnapInfoFail        ResCode = 14004
	CodeOnvifGetPTZCapabilitiesFail ResCode = 14005
	CodeOnvifAddDeviceFail          ResCode = 14006
	CodeOnvifGetDevicesFail         ResCode = 14007
	CodeOnvifDeleteDeviceFail       ResCode = 14008
	CodeOnvifPtzDirectionFail       ResCode = 14009
	CodeOnvifPtzStopFail            ResCode = 14010
)

type FixedHeader struct {
	Code int    `json:"code"`
	Msg  string `json:"msg"` // 仅 code 发生错误时，此参数才有效
}
