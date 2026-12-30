package data

// define common node and point types that have special meaning in
// the system.
const (
	// general point types
	PointTypeChannel      = "channel"
	PointTypeDevice       = "device"
	PointTypeDescription  = "description"
	PointTypeFilePath     = "filePath"
	PointTypeNodeType     = "nodeType"
	PointTypeTombstone    = "tombstone"
	PointTypeScale        = "scale"
	PointTypeOffset       = "offset"
	PointTypeUnits        = "units"
	PointTypeValue        = "value"
	PointTypeValueSet     = "valueSet"
	PointTypeIndex        = "index"
	PointTypeTagPointType = "tagPointType"
	PointTypeTag          = "tag"
	// PointTypeID typically refers to Node ID
	PointTypeID                 = "id"
	PointTypeDebug              = "debug"
	PointTypeInitialized        = "initialized"
	PointTypePollPeriod         = "pollPeriod"
	PointTypeError              = "error"
	PointTypeErrorCount         = "errorCount"
	PointTypeErrorCountReset    = "errorCountReset"
	PointTypeErrorCountEOF      = "errorCountEOF"
	PointTypeErrorCountEOFReset = "errorCountEOFReset"
	PointTypeErrorCountCRC      = "errorCountCRC"
	PointTypeErrorCountCRCReset = "errorCountCRCReset"
	PointTypeErrorCountHR       = "errorCountHR"
	PointTypeErrorCountResetHR  = "errorCountResetHR"
	PointTypeSyncCount          = "syncCount"
	PointTypeSyncCountReset     = "syncCountReset"

	// PointTypeRxBytes and PointTypeTxBytes total the bytes a client
	// receives and sends on its link.
	PointTypeRxBytes      = "rxBytes"
	PointTypeTxBytes      = "txBytes"
	PointTypeRxBytesReset = "rxBytesReset"
	PointTypeTxBytesReset = "txBytesReset"

	// PointTypeBytesReportPeriod is how often, in seconds, a client
	// reports rxBytes and txBytes.
	PointTypeBytesReportPeriod = "bytesReportPeriod"

	// PointTypeStoreMetrics turns on the store's metricNats* metrics on an
	// instance's root node. Off when unset.
	PointTypeStoreMetrics = "storeMetrics"
	// PointTypeStoreMetricsPeriod is how often, in seconds, the store
	// reports its metrics.
	PointTypeStoreMetricsPeriod = "storeMetricsPeriod"
	// PointTypeStoreHealth on an instance's root node is "ok" while the
	// store accepts writes, or the error that stopped it. It is written when
	// the state changes.
	PointTypeStoreHealth = "storeHealth"
	// PointTypeStoreStartNats on an instance's root node is how long, in
	// seconds, the embedded NATS server took to open the store at the last
	// start.
	PointTypeStoreStartNats = "storeStartNats"
	// PointTypeStoreStartLoad on an instance's root node is how long, in
	// seconds, the store took to load current values at the last start.
	PointTypeStoreStartLoad = "storeStartLoad"
	// PointTypeStoreAge on an instance's root node is how long the
	// instance keeps history, in seconds, 0 for no limit: the configured
	// age, or the shorter one the store has set because it was short of
	// space. The store writes it when it changes.
	PointTypeStoreAge = "storeAge"

	PointTypeReadOnly   = "readOnly"
	PointTypeURI        = "uri"
	PointTypeDisabled   = "disabled"
	PointTypeControlled = "controlled"

	// Edge points that say what an edge means for the node below it.
	// A node that owns something outside the tree -- a bus, a line, a
	// socket -- has one primary edge that runs its client, and any
	// number of mirror edges that exist for organization and access
	// control and run nothing. Edges for nodes with no primary location,
	// such as a user or a group, carry neither point. See
	// docs/ref/data.md#primary-and-mirror-edges.
	PointTypePrimary = "primary"
	PointTypeMirror  = "mirror"

	PointTypePeriod = "period"

	// An device node describes an phyical device -- it may be the
	// cloud server, gateway, etc
	NodeTypeDevice         = "device"
	PointTypeCmdPending    = "cmdPending"
	PointTypeSwUpdateState = "swUpdateState"
	PointTypeStartApp      = "startApp"
	PointTypeStartSystem   = "startSystem"
	PointTypeUpdateOS      = "updateOS"
	PointTypeUpdateApp     = "updateApp"
	PointTypeOnline        = "online"

	PointTypeSwUpdateRunning      = "swUpdateRunning"
	PointTypeSwUpdateError        = "swUpdateError"
	PointTypeSwUpdatePercComplete = "swUpdatePercComplete"
	PointTypeVersionOS            = "versionOS"
	PointTypeVersionApp           = "versionApp"
	PointTypeVersionHW            = "versionHW"

	// user node describes a system user and is used to control
	// access to the system (typically through web UI)
	NodeTypeUser       = "user"
	PointTypeFirstName = "firstName"
	PointTypeLastName  = "lastName"
	PointTypePhone     = "phone"
	PointTypeEmail     = "email"
	PointTypePass      = "pass"

	// user edge points
	PointTypeRole       = "role"
	PointValueRoleAdmin = "admin"
	PointValueRoleUser  = "user"

	// User Authentication
	NodeTypeJWT    = "jwt"
	PointTypeToken = "token"

	// modbus nodes
	// in modbus land, terminology is a big backwards, client is master,
	// and server is slave.
	NodeTypeModbus = "modbus"

	PointTypeClientServer = "clientServer"
	PointValueClient      = "client"
	PointValueServer      = "server"

	PointTypePort   = "port"
	PointTypeBaud   = "baud"
	PointTypeHRDest = "hrDest"

	PointTypeProtocol = "protocol"
	PointValueRTU     = "RTU"
	PointValueTCP     = "TCP"
	PointTypeTimeout  = "timeout"

	NodeTypeModbusIO = "modbusIo"

	// FIXME, should we change modbusIoType to ioType?
	PointTypeModbusIOType           = "modbusIoType"
	PointValueModbusDiscreteInput   = "modbusDiscreteInput"
	PointValueModbusCoil            = "modbusCoil"
	PointValueModbusInputRegister   = "modbusInputRegister"
	PointValueModbusHoldingRegister = "modbusHoldingRegister"

	PointTypeDataFormat = "dataFormat"
	PointValueUINT16    = "uint16"
	PointValueINT16     = "int16"
	PointValueUINT32    = "uint32"
	PointValueINT32     = "int32"
	PointValueFLOAT32   = "float32"

	NodeTypeOneWire   = "oneWire"
	NodeTypeOneWireIO = "oneWireIO"

	// A group node is used to group users and devices
	// or generally to add structure to the node graph.
	NodeTypeGroup = "group"

	NodeTypeDb = "db"

	PointTypeBucket = "bucket"
	PointTypeOrg    = "org"

	// PointTypeExpandKeyLabels writes each label in a point key that was
	// written as a label set -- name=value pairs joined by commas, which is
	// what a Prometheus scrape produces -- as its own database label, so a
	// scraped series queries the way the Prometheus series it came from did.
	// The parse is strict, so keys from every other client are left alone.
	PointTypeExpandKeyLabels = "expandKeyLabels"

	// PointTypeDbType selects which time series database the db client
	// writes to. An empty value is treated as InfluxDB for backwards
	// compatibility.
	PointTypeDbType           = "dbType"
	PointValueInfluxDb        = "influxdb"
	PointValueVictoriaMetrics = "victoriaMetrics"

	// a rule node describes a rule that may run on the system
	NodeTypeRule = "rule"

	PointTypeActive = "active"

	NodeTypeCondition = "condition"

	PointTypeConditionType = "conditionType"
	PointValuePointValue   = "pointValue"
	PointValueSchedule     = "schedule"

	PointTypeNodeID = "nodeID"

	// PointTypeDepth on a nodes request asks for descendants as well:
	// 1 returns children with their children, and so on.
	PointTypeDepth = "depth"

	PointTypeTrigger = "trigger"

	PointTypeStart   = "start"
	PointTypeEnd     = "end"
	PointTypeWeekday = "weekday"
	PointTypeDate    = "date"

	PointTypePointID    = "pointID"
	PointTypePointKey   = "pointKey"
	PointTypePointType  = "pointType"
	PointTypePointIndex = "pointIndex"
	PointTypeValueType  = "valueType"
	PointValueNumber    = "number"
	PointValueOnOff     = "onOff"
	PointValueText      = "text"

	PointTypeOperator     = "operator"
	PointValueGreaterThan = ">"
	PointValueLessThan    = "<"
	PointValueEqual       = "="
	PointValueNotEqual    = "!="
	PointValueOn          = "on"
	PointValueOff         = "off"
	PointValueContains    = "contains"

	PointTypeValueText = "valueText"

	PointTypeMinActive   = "minActive"
	PointTypeMinInactive = "minInactive"

	// NodeTypeFunction runs a script that sets named outputs from named
	// inputs. See docs/user/function.md.
	NodeTypeFunction = "function"

	PointTypeScript = "script"
	// PointTypeMinInterval is the shortest time in seconds between two runs.
	// PointTypePeriod also runs the script when nothing changes.
	PointTypeMinInterval = "minInterval"

	// The points of an input are keyed by its name in the script. It is
	// either read from a node, or a value entered on the function.
	PointTypeInputNode = "inputNode"
	PointTypeInputType = "inputType"
	// PointTypeInputKey is PointValueAllKeys for a set with every key
	PointTypeInputKey      = "inputKey"
	PointTypeInputMaxAge   = "inputMaxAge"
	PointTypeInputOptional = "inputOptional"
	PointTypeInputValue    = "inputValue"

	// The points of an output are keyed by its name in the script, which is
	// also the type of the point that holds it on the function.
	// PointTypeOutputNode is PointValueSelf, or a node to send it to as well.
	// PointTypeUnits is keyed the same way.
	PointTypeOutputNode    = "outputNode"
	PointTypeOutputType    = "outputType"
	PointTypeOutputKey     = "outputKey"
	PointTypeOutputInitial = "outputInitial"
	// PointTypeOutputSetting sends an output as a setting, which is always
	// stored, rather than as a sample
	PointTypeOutputSetting = "outputSetting"
	// PointTypeOutputRepeat sends an output on every run, changed or not
	PointTypeOutputRepeat = "outputRepeat"
	// PointTypeFunctionState is what the functions of a script that
	// remember something keep between runs, such as when a condition
	// started. The key is the name the script gave the call.
	PointTypeFunctionState = "functionState"

	PointValueSelf    = "self"
	PointValueAllKeys = "*"

	// PointTypeRecordPolicy sets which points of a node, and of the nodes
	// below it, the store keeps. The key is the point type it applies to;
	// key 0 is the default for every sample. PointTypeRecordPeriod
	// (seconds) and PointTypeRecordMinChange (in the units of the point)
	// are keyed the same way. See docs/ref/store.md.
	PointTypeRecordPolicy    = "recordPolicy"
	PointTypeRecordPeriod    = "recordPeriod"
	PointTypeRecordMinChange = "recordMinChange"

	// PointTypeFieldMode set to 1 stores every point of a node and the
	// nodes below it, whatever the policies say. The store sets it back to
	// 0 when 15 minutes have passed since the time of the point.
	PointTypeFieldMode = "fieldMode"

	PointValueRecordAll    = "all"
	PointValueRecordNone   = "none"
	PointValueRecordPeriod = "period"
	PointValueRecordChange = "change"
	PointValueRecordSlope  = "slope"
	// PointValueRecordSample says points of a type are samples, and leaves
	// how many are stored to the node's default or a policy above it.
	PointValueRecordSample = "sample"

	NodeTypeAction         = "action"
	NodeTypeActionInactive = "actionInactive"

	PointTypeAction = "action"

	PointValueNotify    = "notify"
	PointValueSetValue  = "setValue"
	PointValuePlayAudio = "playAudio"

	PointTypeRepeatInterval = "repeatInterval"
	PointTypeLoop           = "loop"

	// Notifications and messages travel as points carrying a JSON payload
	// (see data/notification.go and data/message.go). A notification says
	// what happened; a message says what happened and who to send it to.
	// Both use a fixed key so a node carries only its most recent one --
	// history lives in the JetStream stream.
	PointTypeNotification = "notification"
	PointTypeMessage      = "message"

	NodeTypeMsgService = "msgService"

	PointTypeService = "service"

	PointValueTwilio = "twilio"
	PointValueSMTP   = "smtp"
	PointValueNtfy   = "ntfy"

	PointTypeSID       = "sid"
	PointTypeAuthToken = "authToken"
	PointTypeFrom      = "from"
	PointTypeUsername  = "username"
	PointTypeTopic     = "topic"

	// MQTT clients. An mqtt node holds the connection -- a blank uri means the
	// broker built into this instance -- and its mqttSub children map topics
	// into points.
	NodeTypeMqtt    = "mqtt"
	NodeTypeMqttSub = "mqttSub"

	// NodeTypeMqttDevice is created automatically from a topic schema and
	// holds the points extracted from the topics below it.
	NodeTypeMqttDevice = "mqttDevice"

	// PointTypeTopicSchema names the levels of a topic, such as
	// "{site}/{gateway}/{device}", so nodes can be created from topics as they
	// arrive. Plain MQTT says nothing about which level is which, and this
	// supplies exactly that.
	PointTypeTopicSchema = "topicSchema"

	// PointTypeMaxNodes bounds how many nodes a topic schema creates, so a
	// topic level carrying an unbounded value cannot grow the tree without
	// limit.
	PointTypeMaxNodes = "maxNodes"

	// PointTypePath locates the value inside a JSON payload, written in dot
	// notation such as $.a.b[0]. A blank path maps the whole payload.
	PointTypePath = "path"

	// PointTypeSparkplug enables Sparkplug B handling on an mqtt node. Birth
	// certificates describe every metric, so the nodes below are created from
	// the data rather than configured.
	PointTypeSparkplug = "sparkplug"

	NodeTypeSparkplugGroup  = "sparkplugGroup"
	NodeTypeSparkplugNode   = "sparkplugNode"
	NodeTypeSparkplugDevice = "sparkplugDevice"

	// PointTypeSparkplugAlias holds the alias assignments from an edge node's
	// birth certificates as a JSON object of alias to metric name. Keeping it
	// on the sparkplugNode node means data that arrives after a restart
	// resolves straight away rather than waiting for a rebirth.
	PointTypeSparkplugAlias = "sparkplugAlias"

	NodeTypeVariable      = "variable"
	PointTypeVariableType = "variableType"

	NodeTypeSync = "sync"

	// NodeTypeDeviceCred is a credential for one device. It sits under the
	// device node on the upstream and holds only the public key; the
	// authorizer scopes a connection presenting the matching seed to that
	// device's data. The seed stays in a file on the device (never a point,
	// since a device's points replicate upstream) and the device's sync
	// nodes carry the public key so it can be read off the device. See
	// docs/ref/security.md.
	NodeTypeDeviceCred   = "deviceCred"
	PointTypePubKey      = "pubKey"
	PointTypeLastConnect = "lastConnect"
	// PointTypePending marks a credential a device enrolled itself with
	// that an operator has not approved yet. It authorizes nothing until
	// cleared.
	PointTypePending = "pending"
	// PointTypeEnrolledBy is the enrollment token node a device used to
	// enroll a credential, so an operator can tell which token, and which
	// group, a pending credential came through.
	PointTypeEnrolledBy = "enrolledBy"

	// NodeTypeEnrollToken is a token, kept under the upstream root or a
	// group, that lets a device with no credential ask for one. A device
	// the enrollment creates is placed under the token's parent. It holds
	// only a hash of the token. A sync node carries the token itself as
	// enrollToken.
	NodeTypeEnrollToken  = "enrollToken"
	PointTypeTokenHash   = "tokenHash"
	PointTypeAutoApprove = "autoApprove"
	PointTypeExpires     = "expires"
	PointTypeEnrollToken = "enrollToken"

	// PointTypePSK is the pre-shared key on a network manager connection.
	PointTypePSK = "psk"

	PointTypeMetricNatsCycleNodePoint          = "metricNatsCycleNodePoint"
	PointTypeMetricNatsCycleNodeEdgePoint      = "metricNatsCycleNodeEdgePoint"
	PointTypeMetricNatsCycleNode               = "metricNatsCycleNode"
	PointTypeMetricNatsCycleNodeChildren       = "metricNatsCycleNodeChildren"
	PointTypeMetricNatsPendingNodePoint        = "metricNatsPendingNodePoint"
	PointTypeMetricNatsPendingNodeEdgePoint    = "metricNatsPendingNodeEdgePoint"
	PointTypeMetricNatsThroughputNodePoint     = "metricNatsThroughputNodePoint"
	PointTypeMetricNatsThroughputNodeEdgePoint = "metricNatsThroughputNodeEdgePoint"

	// serial MCU clients
	NodeTypeSerialDev = "serialDev"
	// PointTypeProtocol on a serialDev node selects the wire protocol.
	// An empty value means PointValueProtocolBinary so existing nodes
	// keep working with no migration.
	PointValueProtocolBinary = "binary" // COBS framed binary packets
	PointValueProtocolShell  = "shell"  // Zephyr console shell, ASCII
	// PointTypeLogConsole mirrors the MCU console to the SIOT server log.
	// Shell protocol only.
	PointTypeLogConsole       = "logConsole"
	PointTypeRx               = "rx"
	PointTypeTx               = "tx"
	PointTypeHrRx             = "hrRx"
	PointTypeRxReset          = "rxReset"
	PointTypeTxReset          = "txReset"
	PointTypeHrRxReset        = "hrRxReset"
	PointTypeLog              = "log"
	PointTypeUptime           = "uptime"
	PointTypeMaxMessageLength = "maxMessageLength"
	PointTypeSyncParent       = "syncParent"
	// PointTypeFirmwarePath names a signed MCUboot image on the local
	// filesystem. In shell mode, an image newer than the MCU's running
	// firmware is uploaded over SMP and marked for test.
	PointTypeFirmwarePath = "firmwarePath"
	// PointTypeFwVersion is the version of the image the MCU is running,
	// reported by the MCU as "major.minor.revision[.build]".
	PointTypeFwVersion = "fwVersion"
	// PointTypeFwStagedVersion is the version of the image waiting in the
	// MCU's second slot, or "" or "none" when there is none.
	PointTypeFwStagedVersion = "fwStagedVersion"
	// PointTypeFwPending is 1 when the staged image is marked for test and
	// waits for the MCU to apply it.
	PointTypeFwPending = "fwPending"
	// PointTypeFwApply set to 1 asks the MCU to apply a pending image now.
	PointTypeFwApply = "fwApply"
	// PointTypeFwAutoApply set to 1 applies a newly staged image right away,
	// as if fwApply were set once the upload completes.
	PointTypeFwAutoApply = "fwAutoApply"
	// PointTypeFwAttemptHash is the hash of the last image staged on the MCU.
	// It persists across restarts so an image the MCU did not keep is not
	// uploaded again. Clear it to retry the same image.
	PointTypeFwAttemptHash = "fwAttemptHash"

	// CAN bus clients
	NodeTypeCanBus               = "canBus"
	PointTypeBitRate             = "bitRate"
	PointTypeMsgsInDb            = "msgsInDb"
	PointTypeSignalsInDb         = "signalsInDb"
	PointTypeMsgsRecvdDb         = "msgsRecvdDb"
	PointTypeMsgsRecvdDbReset    = "msgsRecvdDbReset"
	PointTypeMsgsRecvdOther      = "msgsRecvdOther"
	PointTypeMsgsRecvdOtherReset = "msgsRecvdOtherReset"

	// Browser
	PointTypeURL              = "url"
	PointTypeRotate           = "rotate"
	PointTypeKeyboardScale    = "keyboardscale"
	PointTypeFullscreen       = "fullscreen"
	PointTypeDefaultDialogs   = "defaultdialogs"
	PointTypeDialogColor      = "dialogcolor"
	PointTypeTouchQuirk       = "touchquirk"
	PointTypeRetryInterval    = "retryinterval"
	PointTypeExceptionURL     = "exceptionurl"
	PointTypeIgnoreCertErr    = "ignorecerterr"
	PointTypeDisableSandbox   = "disablesandbox"
	PointTypeDebugPort        = "debugport"
	PointTypeScreenResolution = "screenresolution"
	PointTypeDisplayCard      = "displaycard"

	NodeTypeSignalGenerator = "signalGenerator"

	PointTypeSignalType   = "signalType"
	PointTypeMinValue     = "minValue"
	PointTypeMaxValue     = "maxValue"
	PointTypeInitialValue = "initialValue"
	PointTypeRoundTo      = "roundTo"
	PointTypeSampleRate   = "sampleRate"
	PointTypeDestination  = "destination"
	PointTypeBatchPeriod  = "batchPeriod"
	PointTypeFrequency    = "frequency"
	PointTypeMinIncrement = "minIncrement"
	PointTypeMaxIncrement = "maxIncrement"

	NodeTypeFile      = "file"
	PointTypeName     = "name"
	PointTypeData     = "data"
	PointTypeBinary   = "binary"
	PointTypeSize     = "size"
	PointTypeHash     = "hash"
	PointTypeDownload = "download"
	PointTypeProgress = "progress"

	// PointTypeCreated is when a node came into existence, written once and
	// never rewritten, which is what orders provisioning files uploaded
	// through the UI.
	PointTypeCreated = "created"

	// provisioning reads files from a directory and from file nodes under the
	// provisioning node, applying each one the way siot import does
	NodeTypeProvisioning     = "provisioning"
	NodeTypeProvisioningFile = "provisioningFile"

	// PointTypeProvisionHash is the SHA-256 of the contents provisioning last
	// applied from a source. It is distinct from PointTypeHash, which the file
	// client maintains to describe the contents themselves.
	PointTypeProvisionHash = "provisionHash"

	PointTypeRate   = "rate"
	PointTypeRateHR = "rateHR"
	NodeTypeMetrics = "metrics"

	PointTypeType          = "type"
	PointValueApp          = "app"
	PointValueProcess      = "process"
	PointValueAllProcesses = "allProcesses"
	PointValueSystem       = "system"
	PointValuePrometheus   = "prometheus"
	// PointValueNatsServer selects the embedded NATS server's own
	// statistics: store use, connections, and traffic.
	PointValueNatsServer = "natsServer"

	// PointTypeCounterDelta enables publishing a per-period delta alongside
	// the raw value of each counter a Prometheus endpoint reports. A counter
	// is monotonic, so the raw value answers "how many since start" while the
	// delta answers "how many this period", which is the reading a rule can
	// act on.
	PointTypeCounterDelta = "counterDelta"

	// PointTypeMaxSeries bounds how many samples a single scrape publishes,
	// so an endpoint with more series than expected cannot grow one node out
	// of proportion to the rest of the tree.
	PointTypeMaxSeries = "maxSeries"

	// CounterDeltaSuffix is appended to a counter's metric name to form the
	// point type its per-period delta is published under. Prometheus reserves
	// _total, _sum, _count, and _bucket, so this cannot be mistaken for one
	// of its conventions.
	CounterDeltaSuffix = "_delta"

	PointTypeCount = "count"

	// Sys Metrics
	PointTypeMetricSysLoad            = "metricSysLoad"
	PointTypeMetricSysCPUPercent      = "metricSysCPUPercent"
	PointTypeMetricSysMem             = "metricSysMem"
	PointTypeMetricSysMemUsedPercent  = "metricSysMemUsedPercent"
	PointTypeMetricSysDiskUsedPercent = "metricSysDiskUsedPercent"
	PointTypeMetricSysNetBytesRecv    = "metricSysNetBytesRecv"
	PointTypeMetricSysNetBytesSent    = "metricSysNetBytesSent"
	PointTypeMetricSysUptime          = "metricSysUptime"
	// current clock of a CPU in MHz, keyed by cpu0, cpu1, and so on
	PointTypeMetricSysCPUFreq = "metricSysCPUFreq"
	// fan tachometer reading in RPM
	PointTypeMetricSysFanSpeed = "metricSysFanSpeed"
	// fan drive level, 0-255, as reported by the hwmon pwm interface
	PointTypeMetricSysFanPWM = "metricSysFanPWM"
	// current state of a thermal cooling device. Anything above zero means
	// the thermal governor is limiting the system, so a rising cpufreq or
	// devfreq state is the system giving up performance to stay cool.
	PointTypeMetricSysCoolingState = "metricSysCoolingState"
	// highest state a cooling device supports, which gives the scale the
	// current state is measured against
	PointTypeMetricSysCoolingStateMax = "metricSysCoolingStateMax"

	// NATS server metrics, from the embedded server's Varz and Jsz. The
	// counters are totals since the server started.
	PointTypeMetricNatsServerStoreBytes       = "metricNatsServerStoreBytes"
	PointTypeMetricNatsServerStoreDisk        = "metricNatsServerStoreDisk"
	PointTypeMetricNatsServerAPIErrors        = "metricNatsServerAPIErrors"
	PointTypeMetricNatsServerSlowConsumers    = "metricNatsServerSlowConsumers"
	PointTypeMetricNatsServerConnections      = "metricNatsServerConnections"
	PointTypeMetricNatsServerStaleConnections = "metricNatsServerStaleConnections"
	// messages and bytes, keyed by PointKeyIn and PointKeyOut
	PointTypeMetricNatsServerMsgs  = "metricNatsServerMsgs"
	PointTypeMetricNatsServerBytes = "metricNatsServerBytes"
	PointKeyIn                     = "in"
	PointKeyOut                    = "out"

	// App Metrics
	PointTypeMetricAppAlloc        = "metricAppAlloc"
	PointTypeMetricAppNumGoroutine = "metricAppNumGoroutine"

	// process metrics
	PointTypeMetricProcCPUPercent = "metricProcCPUPercent"
	PointTypeMetricProcMemPercent = "metricProcMemPercent"
	PointTypeMetricProcMemRSS     = "metricProcMemRSS"

	PointTypeHost                = "host"
	PointTypeHostBootTime        = "hostBootTime"
	PointKeyHostname             = "hostname"
	PointKeyOS                   = "os"
	PointKeyPlatform             = "platform"
	PointKeyPlatformFamily       = "platformFamily"
	PointKeyPlatformVersion      = "platformVersion"
	PointKeyKernelVersion        = "kernelVersion"
	PointKeyKernelArch           = "kernelArch"
	PointKeyVirtualizationSystem = "virtualizationSystem"
	PointKeyVirtualizationRole   = "virtualizationRole"

	PointKeyUsedPercent = "usedPercent"
	PointKeyTotal       = "total"
	PointKeyAvailable   = "available"
	PointKeyUsed        = "used"
	PointKeyFree        = "free"

	NodeTypeShelly   = "shelly"
	NodeTypeShellyIo = "shellyIo"

	PointTypeSwitch      = "switch"
	PointTypeSwitchSet   = "switchSet"
	PointTypeInput       = "input"
	PointTypeLight       = "light"
	PointTypeLightSet    = "lightSet"
	PointTypeDeviceID    = "deviceID"
	PointTypeIP          = "ip"
	PointTypeVoltage     = "voltage"
	PointTypeCurrent     = "current"
	PointTypePower       = "power"
	PointTypeTemperature = "temp"
	PointTypeBrightness  = "brightness"
	PointTypeWhite       = "white"
	PointTypeLightTemp   = "lightTemp"
	PointTypeTransition  = "transition"
	PointTypeOffline     = "offline"

	// Points a Shelly device reports beyond the on/off state of its outputs.
	// Which ones appear depends on the components the device reports, not on
	// its model. See the shelly client.
	PointTypeGeneration    = "gen"
	PointTypeModel         = "model"
	PointTypeEnergy        = "energy"
	PointTypeHumidity      = "humidity"
	PointTypePosition      = "position"
	PointTypePositionSet   = "positionSet"
	PointTypeCoverState    = "coverState"
	PointTypeBattery       = "battery"
	PointTypeBatteryLevel  = "batteryLevel"
	PointTypeExternalPower = "externalPower"
	PointTypePowerFactor   = "powerFactor"
	PointTypeApparentPower = "apparentPower"
	PointTypeAlarm         = "alarm"

	PointTypeTimeSync  = "timeSync"
	PointTypeConnected = "connected"

	NodeTypeNetworkManager       = "networkManager"
	NodeTypeNetworkManagerDevice = "networkManagerDevice"
	NodeTypeNetworkManagerConn   = "networkManagerConn"

	NodeTypeNTP             = "ntp"
	PointTypeServer         = "server"
	PointTypeFallbackServer = "fallbackServer"

	NodeTypeUpdate           = "update"
	PointTypeOSUpdate        = "osUpdate"
	PointTypeAppUpdate       = "appUpdate"
	PointTypePrefix          = "prefix"
	PointTypeDownloadOS      = "downloadOS"
	PointTypeOSDownloaded    = "osDownloaded"
	PointTypeDiscardDownload = "discardDownload"
	PointTypeReboot          = "reboot"
	PointTypeAutoReboot      = "autoReboot"
	PointTypeAutoDownload    = "autoDownload"
	PointTypeDirectory       = "directory"
	PointTypeRefresh         = "refresh"

	// points for networking config
	PointTypeStaticIP = "staticIP"
	PointTypeAddress  = "address"
	PointTypeNetmask  = "netmask"
	PointTypeGateway  = "gateway"

	// GPS client
	NodeTypeGPS = "gps"

	PointTypeGPSSource        = "gpsSource"
	PointValueGPSSourceSerial = "serial"
	PointValueGPSSourceGpsd   = "gpsd"
	PointValueGPSSourceSim    = "sim"

	// GPS output points
	PointTypeLatitude  = "latitude"  // degrees, +N
	PointTypeLongitude = "longitude" // degrees, +E
	PointTypeAltitude  = "altitude"  // meters above mean sea level
	PointTypeSpeed     = "speed"     // meters/second over ground
	PointTypeHeading   = "heading"   // degrees true, 0-360
	PointTypeNumSat    = "numSat"    // satellites used in fix
	PointTypeHDOP      = "hdop"      // horizontal dilution of precision
	PointTypeGPSTime   = "gpsTime"   // Unix epoch seconds reported by the source

	// Normalized GPS fix dimensionality, following gpsd's TPV mode encoding.
	// Numeric rather than a string enum so it can be stored in metrics-only
	// databases such as Victoria Metrics, which store strings as 0.
	PointTypeFixType  = "fixType"
	PointValueFixNone = 0 // no fix, or fix status unknown
	PointValueFix2D   = 2
	PointValueFix3D   = 3

	// Normalized GPS fix augmentation quality, following the NMEA GGA fix
	// quality encoding, which covers every case the three sources report.
	PointTypeFixQuality           = "fixQuality"
	PointValueFixQualityNone      = 0
	PointValueFixQualityGPS       = 1
	PointValueFixQualityDGPS      = 2
	PointValueFixQualityPPS       = 3
	PointValueFixQualityRTKFixed  = 4
	PointValueFixQualityRTKFloat  = 5
	PointValueFixQualityEstimated = 6
	PointValueFixQualityManual    = 7
	PointValueFixQualitySimulated = 8

	// Which GPS fixes are stored: one this far in meters from the last
	// stored fix, one this many seconds after it, or all of them.
	PointTypeRecordDistance = "recordDistance"
	PointTypeRecordInterval = "recordInterval"
	PointTypeRecordAll      = "recordAll"

	// GPS gpsd source config
	PointTypeGpsdAddress = "gpsdAddress" // host:port, default localhost:2947

	// GPS simulation config
	PointTypeSimLatitude    = "simLatitude"    // starting latitude
	PointTypeSimLongitude   = "simLongitude"   // starting longitude
	PointTypeSimSpeed       = "simSpeed"       // meters/second
	PointTypeSimHeading     = "simHeading"     // starting heading, degrees true
	PointTypeSimHeadingRate = "simHeadingRate" // max heading change, degrees/second
	PointTypeSimReset       = "simReset"       // move the track back to the start

	// GPIO client. A gpio node is one line on a Linux GPIO character device.
	NodeTypeGPIO = "gpio"

	// Line selection. Chip is a chip name ("gpiochip0"), a chip label, a full
	// device path, or "sim" for a line with no hardware behind it. Line is a
	// line offset ("17") or the kernel's name for the line ("FLOAT_SW").
	PointTypeChip = "chip"
	PointTypeLine = "line"

	// Resolved line identity, published by the client
	PointTypeLineOffset = "lineOffset"
	PointTypeLineName   = "lineName"

	PointTypeDirection = "direction"
	PointValueInput    = "input"
	PointValueOutput   = "output"

	// Internal bias, inputs mainly. An empty value leaves the bias as-is.
	PointTypeBias          = "bias"
	PointValuePullUp       = "pullUp"
	PointValuePullDown     = "pullDown"
	PointValueBiasDisabled = "biasDisabled"

	// Output drive. An empty value is push-pull.
	PointTypeDrive       = "drive"
	PointValuePushPull   = "pushPull"
	PointValueOpenDrain  = "openDrain"
	PointValueOpenSource = "openSource"

	// ActiveLow inverts the line: a low line reads and drives as active
	PointTypeActiveLow = "activeLow"

	// Debounce is the kernel debounce period in ms, inputs only
	PointTypeDebounce = "debounce"

	// PointValueSim selects a simulated resource rather than a real one
	PointValueSim = "sim"

	// The Particle client connects to the Particle cloud and turns the
	// events it publishes into points.
	NodeTypeParticle = "particle"

	// The Browser client drives a browser on this host's display.
	NodeTypeBrowser = "browser"

	// IIO client. An iio node is one Linux Industrial I/O device -- an ADC,
	// a DAC, or a sensor the kernel presents through the same interface --
	// and an iioChannel node is one channel on that device.
	NodeTypeIIO        = "iio"
	NodeTypeIIOChannel = "iioChannel"

	// Resolved device identity, published by the IIO client
	PointTypeDeviceName = "deviceName"
	PointTypeDevicePath = "devicePath"

	// Device level IIO settings, written to sysfs when set
	PointTypeSampleFrequency = "sampleFrequency"
	PointTypeOversampling    = "oversampling"

	// ChannelType is the measured quantity an IIO channel reports:
	// "voltage", "current", "temp", "accel", and so on.
	PointTypeChannelType = "channelType"

	// MinChange is how far a value must move from the last published one
	// before it is sent again, which keeps ADC noise out of the store.
	PointTypeMinChange = "minChange"

	// Dashboards are trees of nodes: a dashboard holds widget and link
	// nodes, and a widget binds its props to points on other nodes. No
	// client runs for any of them; the web UI renders them. See
	// docs/user/dashboards.md.
	NodeTypeDashboard = "dashboard"
	NodeTypeWidget    = "widget"
	NodeTypeLink      = "link"

	// Layout is the dashboard's widget host: a reflowing grid or a scaled
	// canvas.
	PointTypeLayout       = "layout"
	PointValueGrid        = "grid"
	PointValueCanvas      = "canvas"
	PointTypeCols         = "cols"
	PointTypeCanvasWidth  = "canvasWidth"
	PointTypeCanvasHeight = "canvasHeight"

	// A widget names its component and its place: columns and rows on a
	// grid, canvas units on a canvas. Z orders overlapping widgets on a
	// canvas, higher drawn on top.
	PointTypeComponent = "component"
	PointTypeX         = "x"
	PointTypeY         = "y"
	PointTypeW         = "w"
	PointTypeH         = "h"
	PointTypeZ         = "z"

	// Prop is a static display option, keyed by the option name. A binding
	// is three points keyed by the widget prop it feeds: the node, the
	// point type, and the point key. BindPath is a relative alternative to
	// BindNode, resolved from the dashboard's parent.
	PointTypeProp     = "prop"
	PointTypeBindNode = "bindNode"
	PointTypeBindType = "bindType"
	PointTypeBindKey  = "bindKey"
	PointTypeBindPath = "bindPath"

	// A link joins two widget ports, "<widgetID>.<port>", with interior
	// vertices keyed by index as "x,y". From is shared with other types.
	PointTypeTo            = "to"
	PointTypeRouting       = "routing"
	PointValueDirect       = "direct"
	PointValueOrthogonal   = "orthogonal"
	PointTypeVertex        = "vertex"
	PointTypeHomeDashboard = "homeDashboard"
	// HomeVia is the parent the home dashboard is opened under, so a
	// mirrored dashboard's relative bindings start from the right place.
	PointTypeHomeVia = "homeVia"

	// Search on a nodes.<anchor>.all request finds nodes below the anchor
	// by description, ID, or type; Limit caps the matches returned.
	PointTypeSearch = "search"
	PointTypeLimit  = "limit"
)
