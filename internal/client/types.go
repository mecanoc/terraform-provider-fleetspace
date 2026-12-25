package client

// Types mirror the OpenAPI contract of Proxmox Fleet spaces 0.9.0.
// The API refuses unknown fields: never add one that is not in the contract.

type Gauge struct {
	Used  int64 `json:"used"`
	Limit int64 `json:"limit"`
}

type Usage struct {
	VMs       Gauge `json:"vms"`
	VCPUs     Gauge `json:"vcpus"`
	MemoryMiB Gauge `json:"memory_mib"`
	DiskGiB   Gauge `json:"disk_gib"`
	Images    Gauge `json:"images"`
	ImagesGiB Gauge `json:"images_gib"`
}

type NetworkOption struct {
	ID      string  `json:"id"`
	Name    string  `json:"name"`
	Subnet  *string `json:"subnet"`
	Default bool    `json:"default"`
}

type StorageOption struct {
	ID      string `json:"id"`
	Default bool   `json:"default"`
}

type BackupPlanOption struct {
	ID    string `json:"id"`
	Label string `json:"label"`
}

type Space struct {
	ID             string             `json:"id"`
	Name           string             `json:"name"`
	Suspended      bool               `json:"suspended"`
	NamePrefix     string             `json:"name_prefix"`
	Networks       []NetworkOption    `json:"networks"`
	Storages       []StorageOption    `json:"storages"`
	BackupPlans    []BackupPlanOption `json:"backup_plans"`
	CPUTypes       []string           `json:"cpu_types"`
	Usage          Usage              `json:"usage"`
	MaxUploadBytes int64              `json:"max_upload_bytes"`
}

type Failure struct {
	Code    string `json:"code"`
	Message string `json:"message"`
}

type Operation struct {
	ID    string   `json:"id"`
	Kind  string   `json:"kind"`
	State string   `json:"state"`
	Step  string   `json:"step"`
	VM    *string  `json:"vm"`
	Image *string  `json:"image"`
	Error *Failure `json:"error"`
}

type ImageCreate struct {
	Name      string `json:"name"`
	Format    string `json:"format"`
	SizeBytes int64  `json:"size_bytes"`
	SHA256    string `json:"sha256"`
}

type Image struct {
	ID               string   `json:"id"`
	Name             string   `json:"name"`
	Format           string   `json:"format"`
	State            string   `json:"state"`
	SizeBytes        int64    `json:"size_bytes"`
	VirtualSizeBytes *int64   `json:"virtual_size_bytes"`
	SHA256           string   `json:"sha256"`
	Error            *Failure `json:"error"`
}

type CPU struct {
	Cores   int64  `json:"cores"`
	Sockets int64  `json:"sockets"`
	Type    string `json:"type"`
}

type CPUSpec struct {
	Cores   int64   `json:"cores"`
	Sockets int64   `json:"sockets"`
	Type    *string `json:"type,omitempty"`
	NUMA    bool    `json:"numa"`
}

type Disk struct {
	ID      string `json:"id"`
	SizeGiB int64  `json:"size_gib"`
	Storage string `json:"storage"`
	Boot    bool   `json:"boot"`
}

type DiskCreate struct {
	Image    *string `json:"image,omitempty"`
	SizeGiB  *int64  `json:"size_gib,omitempty"`
	Storage  *string `json:"storage,omitempty"`
	Bus      string  `json:"bus"`
	Discard  bool    `json:"discard"`
	SSD      bool    `json:"ssd"`
	IOThread *bool   `json:"iothread,omitempty"`
	Cache    string  `json:"cache"`
	Backup   bool    `json:"backup"`
	IOPS     *int64  `json:"iops,omitempty"`
	MBps     *int64  `json:"mbps,omitempty"`
}

type NIC struct {
	ID        string  `json:"id"`
	Network   *string `json:"network"`
	Model     string  `json:"model"`
	MAC       string  `json:"mac"`
	Connected bool    `json:"connected"`
}

type NICCreate struct {
	Network   *string `json:"network,omitempty"`
	Model     string  `json:"model"`
	MAC       *string `json:"mac,omitempty"`
	Connected bool    `json:"connected"`
	RateMBps  *int64  `json:"rate_mbps,omitempty"`
	Queues    *int64  `json:"queues,omitempty"`
}

type CloudInit struct {
	UserData      string  `json:"user_data"`
	NetworkConfig *string `json:"network_config,omitempty"`
	MetaData      *string `json:"meta_data,omitempty"`
}

type VMCreate struct {
	Name          string       `json:"name"`
	BackupPlan    *string      `json:"backup_plan"` // required by the API, null means "not backed up"
	MemoryMiB     int64        `json:"memory_mib"`
	Disks         []DiskCreate `json:"disks"`
	CPU           CPUSpec      `json:"cpu"`
	BalloonMiB    *int64       `json:"balloon_mib,omitempty"`
	NICs          []NICCreate  `json:"nics"`
	CDROM         *string      `json:"cdrom,omitempty"`
	CloudInit     *CloudInit   `json:"cloud_init,omitempty"`
	Description   string       `json:"description"`
	Tags          []string     `json:"tags"`
	OSType        string       `json:"os_type"`
	Machine       string       `json:"machine"`
	Firmware      string       `json:"firmware"`
	SecureBoot    bool         `json:"secure_boot"`
	TPM           bool         `json:"tpm"`
	GuestAgent    bool         `json:"guest_agent"`
	SerialConsole bool         `json:"serial_console"`
	RNG           bool         `json:"rng"`
	Watchdog      *string      `json:"watchdog,omitempty"`
	Boot          []string     `json:"boot"`
	OnBoot        bool         `json:"on_boot"`
	Protected     bool         `json:"protected"`
	Start         bool         `json:"start"`
}

type VM struct {
	ID              string   `json:"id"`
	VMID            *int64   `json:"vmid"`
	Name            string   `json:"name"`
	State           string   `json:"state"`
	Power           string   `json:"power"`
	Tags            []string `json:"tags"`
	MemoryMiB       int64    `json:"memory_mib"`
	BackupPlan      *string  `json:"backup_plan"`
	Description     string   `json:"description"`
	CPU             CPU      `json:"cpu"`
	BalloonMiB      *int64   `json:"balloon_mib"`
	Disks           []Disk   `json:"disks"`
	NICs            []NIC    `json:"nics"`
	CDROM           *string  `json:"cdrom"`
	CloudInit       bool     `json:"cloud_init"`
	GuestAgent      bool     `json:"guest_agent"`
	OnBoot          bool     `json:"on_boot"`
	Protected       bool     `json:"protected"`
	RestartRequired bool     `json:"restart_required"`
}

// Patch is a partial body: only the keys present are changed, and an explicit
// nil is sent as null (it clears backup_plan, balloon_mib or rate_mbps).
type Patch map[string]any
