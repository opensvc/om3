package drbd

import (
	"bytes"
	"context"
	"encoding/json"
	"encoding/xml"
	"errors"
	"fmt"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/rs/zerolog"

	"github.com/opensvc/om3/v3/core/rawconfig"
	"github.com/opensvc/om3/v3/util/command"
	"github.com/opensvc/om3/v3/util/file"
	"github.com/opensvc/om3/v3/util/funcopt"
	"github.com/opensvc/om3/v3/util/hostname"
	"github.com/opensvc/om3/v3/util/lock"
	"github.com/opensvc/om3/v3/util/plog"
	"github.com/opensvc/om3/v3/util/waitfor"
)

type (
	T struct {
		res string
		log *plog.Logger
	}

	Config struct {
		XMLName   xml.Name         `xml:"config"`
		File      string           `xml:"config,attr"`
		Common    ConfigCommon     `xml:"common"`
		Resources []ConfigResource `xml:"resource"`
	}
	ConfigCommon struct {
		XMLName xml.Name `xml:"common"`
	}
	ConfigResource struct {
		XMLName    xml.Name         `xml:"resource"`
		Name       string           `xml:"name,attr"`
		FileLine   string           `xml:"conf-file-line"`
		Hosts      []ConfigHost     `xml:"host"`
		Connection ConfigConnection `xml:"connection"`
	}
	ConfigConnection struct {
		XMLName xml.Name               `xml:"connection"`
		Hosts   []ConfigConnectionHost `xml:"host"`
	}
	ConfigConnectionHost struct {
		XMLName xml.Name      `xml:"host"`
		Name    string        `xml:"name,attr"`
		Address ConfigAddress `xml:"address"`
	}
	ConfigAddress struct {
		XMLName xml.Name `xml:"address"`
		Family  string   `xml:"family,attr"`
		Port    string   `xml:"port,attr"`
		IP      string   `xml:",chardata"`
	}
	ConfigVolume struct {
		Name     string       `xml:"vnr,attr"`
		Device   ConfigDevice `xml:"device"`
		Disk     string       `xml:"disk"`
		MetaDisk string       `xml:"meta-disk"`
	}
	ConfigDevice struct {
		Path  string `xml:",chardata"`
		Minor string `xml:"minor,attr"`
	}
	ConfigHost struct {
		Name    string         `xml:"name,attr"`
		Volumes []ConfigVolume `xml:"volume"`
		Address ConfigAddress  `xml:"address"`
	}
	Digest struct {
		Ports  map[string]any
		Minors map[string]any

		// Hosts is what each node uses.
		Hosts map[string]HostUse
	}

	// HostUse is the minors and the ports a drbd configuration says a node
	// uses.
	HostUse struct {
		Minors []int
		Ports  []int
	}

	CStateM map[string]string
)

type (
	DrbdShow struct {
		Resource string `json:"resource"`
		ThisHost struct {
			NodeID  int `json:"node-id"`
			Volumes []struct {
				VolumeNr    int    `json:"volume_nr"`
				DeviceMinor int    `json:"device_minor"`
				BackingDisk string `json:"backing-disk"`
				MetaDisk    string `json:"meta-disk"`
			} `json:"volumes"`
		} `json:"_this_host"`
		Connections []struct {
			Paths []struct {
				ThisHost struct {
					Address string `json:"address"`
					Port    int    `json:"port"`
					Family  string `json:"family"`
				} `json:"this_host"`
				RemoteHost struct {
					Address string `json:"address"`
					Port    int    `json:"port"`
					Family  string `json:"family"`
				} `json:"remote_host"`
			} `json:"paths"`
			Cstate string `json:"_cstate"`
			Net    struct {
				Name string `json:"_name"`
			} `json:"net"`
			Volumes []struct {
				VolumeNr int `json:"volume_nr"`
				Disk     struct {
					ResyncWithoutReplication bool `json:"resync-without-replication"`
				} `json:"disk"`
			} `json:"volumes"`
			PeerNodeID int `json:"_peer_node_id"`
		} `json:"connections"`
	}
)

const (
	ConnStateStandAlone        = "StandAlone"
	ConnStateDisconnecting     = "Disconnecting"
	ConnStateUnconnected       = "Unconnected"
	ConnStateTimeout           = "Timeout"
	ConnStateBrokenPipe        = "BrokenPipe"
	ConnStateNetworkFailure    = "NetworkFailure"
	ConnStateProtocolError     = "ProtocolError"
	ConnStateTearDow           = "TearDown"
	ConnStateConnecting        = "Connecting"
	ConnStateConnected         = "Connected"
	ConnStateLegacycConnecting = "WFConnection"
)

var (
	KeyResource       = "resource "
	KeyConnectionMesh = "connection-mesh "
	KeyHosts          = "hosts "
	KeyOn             = "on "
	KeyNodeID         = "node-id "
	KeyDevice         = "device "
	KeyDisk           = "disk "
	KeyMetaDisk       = "meta-disk "
	KeyAddress        = "address "
	KeyVolume         = "volume "

	KeyResourceLen       = len(KeyResource)
	KeyConnectionMeshLen = len(KeyConnectionMesh)
	KeyHostsLen          = len(KeyHosts)
	KeyOnLen             = len(KeyOn)
	KeyNodeIDLen         = len(KeyNodeID)
	KeyDeviceLen         = len(KeyDevice)
	KeyDiskLen           = len(KeyDisk)
	KeyMetaDiskLen       = len(KeyMetaDisk)
	KeyAddressLen        = len(KeyAddress)
	KeyVolumeLen         = len(KeyVolume)

	RetryDelay   = time.Second * 1
	RetryTimeout = time.Second * 10

	ExitCodeDeviceInUse = 11

	// ExitCodeNoUpToDateDisk is the exit code of a state change the kernel
	// refused with "Need access to UpToDate data". A detach gets it while
	// a process holds the device open and the local disk is the only
	// UpToDate one, as when udev still probes a device just brought up.
	ExitCodeNoUpToDateDisk = 17

	isModProbed = false

	// MaxDRBD defines the maximum number of allowable DRBD resources within the system.
	MaxDRBD = 512

	// MinPort defines the minimum port number used for a drbd resource
	MinPort = 7289

	// MaxPort defines the maximum port number used for a drbd resource
	// It is calculated as MinPort + 2 * MaxDRBD to allow other applications to use
	// the ports between MinPort and MaxPort.
	MaxPort = min(65535, MinPort+2*MaxDRBD)

	// waitConnectionStateDelay defines the periodic delay used when polling for
	// connection state changes.
	waitConnectionStateDelay = time.Second * 1

	// waitConnectingOrConnectedTimeout defines the maximum duration to wait for
	// a connection state change to connecting or connected before timing out.
	waitConnectingOrConnectedTimeout = time.Second * 20
)

func New(res string, opts ...funcopt.O) *T {
	t := T{
		res: res,
	}
	_ = funcopt.Apply(&t, opts...)
	return &t
}
func WithLogger(log *plog.Logger) funcopt.O {
	return funcopt.F(func(i interface{}) error {
		t := i.(*T)
		t.log = log
		return nil
	})
}

func ResConfigFile(res string) string {
	return fmt.Sprintf("/etc/drbd.d/%s.res", res)
}

func Dump() ([]byte, error) {
	cmd := command.New(
		command.WithName(drbdadm),
		command.WithVarArgs("dump-xml"),
		command.WithBufferedStdout(),
		command.WithBufferedStderr(),
	)
	b, err := cmd.Output()
	if err != nil {
		// What drbdadm refuses, the file and the line.
		if s := strings.Join(strings.Fields(string(cmd.Stderr())), " "); s != "" {
			err = fmt.Errorf("%w: %s", err, s)
		}
	}
	return b, err
}

func ParseConfig(b []byte) (*Config, error) {
	data := new(Config)
	err := xml.Unmarshal(b, data)
	return data, err
}

func GetConfig() (*Config, error) {
	if b, err := Dump(); err != nil {
		return nil, err
	} else {
		return ParseConfig(b)
	}
}

func (t Config) GetResource(name string) (ConfigResource, bool) {
	for _, resource := range t.Resources {
		if resource.Name == name {
			return resource, true
		}
	}
	return ConfigResource{}, false
}

func (t ConfigResource) GetHost(name string) (ConfigHost, bool) {
	for _, host := range t.Hosts {
		if host.Name == name {
			return host, true
		}
	}
	return ConfigHost{}, false
}

// GetResourceOfMinor returns the resource the node host has on the drbd device
// of this minor, and the name of its volume there.
func (t Config) GetResourceOfMinor(host, minor string) (ConfigResource, string, bool) {
	for _, resource := range t.Resources {
		h, ok := resource.GetHost(host)
		if !ok {
			continue
		}
		for _, volume := range h.Volumes {
			if volume.Device.Minor == minor {
				return resource, volume.Name, true
			}
		}
	}
	return ConfigResource{}, "", false
}

func (t ConfigHost) GetVolume(name string) (ConfigVolume, bool) {
	for _, volume := range t.Volumes {
		if volume.Name == name {
			return volume, true
		}
	}
	return ConfigVolume{}, false
}

func (t Config) GetMinors() map[string]any {
	m := make(map[string]any)
	for _, resource := range t.Resources {
		for _, host := range resource.Hosts {
			for _, volume := range host.Volumes {
				m[volume.Device.Minor] = nil
			}
		}
	}
	return m
}

func (t Config) GetPorts() map[string]any {
	m := make(map[string]any)
	for _, resource := range t.Resources {
		for _, host := range resource.Hosts {
			m[host.Address.Port] = nil
		}
	}
	return m
}

// GetHosts returns the minors and the ports each node uses, sorted.
func (t Config) GetHosts() map[string]HostUse {
	m := make(map[string]HostUse)
	add := func(l []int, s string) []int {
		if i, err := strconv.Atoi(s); err == nil && !slices.Contains(l, i) {
			l = append(l, i)
		}
		return l
	}
	for _, resource := range t.Resources {
		for _, host := range resource.Hosts {
			use := m[host.Name]
			for _, volume := range host.Volumes {
				use.Minors = add(use.Minors, volume.Device.Minor)
			}
			use.Ports = add(use.Ports, host.Address.Port)
			m[host.Name] = use
		}
	}
	for _, use := range m {
		slices.Sort(use.Minors)
		slices.Sort(use.Ports)
	}
	return m
}

func ParseDigest(b []byte) (Digest, error) {
	digest := Digest{}
	config, err := ParseConfig(b)
	if err != nil {
		return digest, err
	}
	digest.Ports = config.GetPorts()
	digest.Minors = config.GetMinors()
	digest.Hosts = config.GetHosts()
	return digest, nil
}

func GetDigest() (Digest, error) {
	if b, err := Dump(); err != nil {
		return Digest{}, err
	} else {
		return ParseDigest(b)
	}
}

func (t *T) Primary(ctx context.Context) error {
	args := []string{"primary", t.res}
	newCmd := func() *command.T {
		return command.New(
			command.WithName(drbdadm),
			command.WithArgs(args),
			command.WithLogger(t.log),
			command.WithCommandLogLevel(zerolog.InfoLevel),
			command.WithStdoutLogLevel(zerolog.InfoLevel),
			command.WithStderrLogLevel(zerolog.ErrorLevel),
			command.WithContext(ctx),
		)
	}
	return retry(ctx, newCmd)
}

func (t *T) PrimaryForce(ctx context.Context) error {
	args := []string{"primary", t.res, "--force"}
	newCmd := func() *command.T {
		return command.New(
			command.WithName(drbdadm),
			command.WithArgs(args),
			command.WithLogger(t.log),
			command.WithCommandLogLevel(zerolog.InfoLevel),
			command.WithStdoutLogLevel(zerolog.InfoLevel),
			command.WithStderrLogLevel(zerolog.ErrorLevel),
			command.WithContext(ctx),
		)
	}
	return retry(ctx, newCmd)
}

func (t *T) Secondary(ctx context.Context) error {
	args := []string{"secondary", t.res}
	newCmd := func() *command.T {
		return command.New(
			command.WithName(drbdadm),
			command.WithArgs(args),
			command.WithLogger(t.log),
			command.WithCommandLogLevel(zerolog.InfoLevel),
			command.WithStdoutLogLevel(zerolog.InfoLevel),
			command.WithStderrLogLevel(zerolog.ErrorLevel),
			command.WithContext(ctx),
		)
	}
	return retry(ctx, newCmd)
}

func (t *T) Adjust(ctx context.Context) error {
	args := []string{"adjust", t.res}
	newCmd := func() *command.T {
		return command.New(
			command.WithName(drbdadm),
			command.WithArgs(args),
			command.WithLogger(t.log),
			command.WithCommandLogLevel(zerolog.InfoLevel),
			command.WithStdoutLogLevel(zerolog.InfoLevel),
			command.WithStderrLogLevel(zerolog.ErrorLevel),
			command.WithContext(ctx),
		)
	}
	return retry(ctx, newCmd)
}

// Resize makes the drbd resource use the current size of the device behind
// it, on every node holding a replica.
//
// The backing device has to have been grown on every node first: drbd can only
// offer what the smallest replica holds.
func (t *T) Resize(ctx context.Context) error {
	args := []string{"resize", t.res}
	newCmd := func() *command.T {
		return command.New(
			command.WithName(drbdadm),
			command.WithArgs(args),
			command.WithLogger(t.log),
			command.WithCommandLogLevel(zerolog.InfoLevel),
			command.WithStdoutLogLevel(zerolog.InfoLevel),
			command.WithStderrLogLevel(zerolog.ErrorLevel),
			command.WithContext(ctx),
		)
	}
	return retry(ctx, newCmd)
}

func (t *T) Connect(ctx context.Context, nodeID string) error {
	f := func(ctx context.Context) error {
		return t.connect(ctx, nodeID)
	}
	return t.withLock(ctx, f, "drbdadm connect", time.Second)
}

func (t *T) connect(ctx context.Context, nodeID string) error {
	args := []string{"connect", t.res, nodeID}
	newCmd := func() *command.T {
		return command.New(
			command.WithName(drbdsetup),
			command.WithArgs(args),
			command.WithLogger(t.log),
			command.WithCommandLogLevel(zerolog.InfoLevel),
			command.WithStdoutLogLevel(zerolog.InfoLevel),
			command.WithStderrLogLevel(zerolog.ErrorLevel),
			command.WithContext(ctx),
		)
	}
	return retry(ctx, newCmd)
}

func (t *T) Disconnect(ctx context.Context) error {
	args := []string{"disconnect", t.res}
	newCmd := func() *command.T {
		return command.New(
			command.WithName(drbdadm),
			command.WithArgs(args),
			command.WithLogger(t.log),
			command.WithCommandLogLevel(zerolog.InfoLevel),
			command.WithStdoutLogLevel(zerolog.InfoLevel),
			command.WithStderrLogLevel(zerolog.ErrorLevel),
			command.WithContext(ctx),
		)
	}
	return retry(ctx, newCmd)
}

func (t *T) Attach(ctx context.Context) error {
	args := []string{"attach", t.res}
	newCmd := func() *command.T {
		return command.New(
			command.WithName(drbdadm),
			command.WithArgs(args),
			command.WithLogger(t.log),
			command.WithCommandLogLevel(zerolog.InfoLevel),
			command.WithStdoutLogLevel(zerolog.InfoLevel),
			command.WithStderrLogLevel(zerolog.ErrorLevel),
			command.WithContext(ctx),
		)
	}
	return retry(ctx, newCmd)
}

// Down takes the resource down. The kernel demotes the resource,
// disconnects and deletes its connections, detaches its disks, then
// deletes it.
//
// The detach is not forced: the kernel waits for the I/O in flight. A
// forced detach aborts that I/O at once, and a backing device completing
// it later, as a ZFS zvol does from its task queue, makes the kernel panic
// on purpose ("potential random memory corruption caused by delayed
// completion of aborted local request").
//
// The kernel refuses the down while a process holds the device open. The
// detach then fails with the exit code 17, and the demote of a device
// open for write fails with the exit code 11. Down runs the command again
// on both codes, until RetryTimeout: this covers a short hold, as a udev
// probe of a device just brought up. When the refusal lasts, the error
// gives what the kernel said, with the processes that hold the device.
func (t *T) Down(ctx context.Context) error {
	args := []string{"down", t.res}
	var stderr []string
	newCmd := func() *command.T {
		stderr = stderr[:0]
		return command.New(
			command.WithName(drbdadm),
			command.WithArgs(args),
			command.WithLogger(t.log),
			command.WithCommandLogLevel(zerolog.InfoLevel),
			command.WithStdoutLogLevel(zerolog.InfoLevel),
			command.WithStderrLogLevel(zerolog.InfoLevel),
			command.WithOnStderrLine(func(s string) {
				if s = strings.TrimSpace(s); s != "" {
					stderr = append(stderr, s)
				}
			}),
			command.WithContext(ctx),
		)
	}
	return t.down(ctx, newCmd, &stderr)
}

// down runs the down command that newCmd makes, with the retries that Down
// describes. stderr holds the stderr lines of the last attempt: when the
// down fails, down adds them to its error.
func (t *T) down(ctx context.Context, newCmd func() *command.T, stderr *[]string) error {
	onRetry := func(exitCode int) {
		if t.log != nil {
			t.log.Infof("drbd %s: down refused (exit code %d), the device may be held open: retry in %s", t.res, exitCode, RetryDelay)
		}
	}
	err := retryOn(ctx, newCmd, onRetry, ExitCodeDeviceInUse, ExitCodeNoUpToDateDisk)
	switch {
	case err == nil:
		return nil
	case len(*stderr) > 0:
		return fmt.Errorf("drbd %s: down: %w: %s", t.res, err, strings.Join(*stderr, "; "))
	default:
		return fmt.Errorf("drbd %s: down: %w", t.res, err)
	}
}

func (t *T) Up(ctx context.Context) error {
	return t.withLock(ctx, t.up, "drbdadm up", time.Second)
}

func (t *T) up(ctx context.Context) error {
	args := []string{"up", t.res}
	newCmd := func() *command.T {
		return command.New(
			command.WithName(drbdadm),
			command.WithArgs(args),
			command.WithLogger(t.log),
			command.WithCommandLogLevel(zerolog.InfoLevel),
			command.WithStdoutLogLevel(zerolog.InfoLevel),
			command.WithStderrLogLevel(zerolog.ErrorLevel),
			command.WithContext(ctx),
		)
	}
	return retry(ctx, newCmd)
}

func (t *T) CreateMD(ctx context.Context, maxPeers int) error {
	args := []string{"create-md", "--force", "--max-peers", fmt.Sprint(maxPeers), t.res}
	cmd := command.New(
		command.WithName(drbdadm),
		command.WithArgs(args),
		command.WithLogger(t.log),
		command.WithCommandLogLevel(zerolog.InfoLevel),
		command.WithStdoutLogLevel(zerolog.InfoLevel),
		command.WithStderrLogLevel(zerolog.InfoLevel),
		command.WithContext(ctx),
	)
	return cmd.Run()
}

// HasMD says whether the backing device of the resource holds drbd
// metadata. A dump-md failing for another reason, as a configuration not
// defining the resource for this host, is an error saying what drbdadm
// said: the command is logged too, for the provision failing on it to tell.
func (t *T) HasMD(ctx context.Context) (bool, error) {
	hasMeta := true
	var lastStderr string
	args := []string{"--", "--force", "dump-md", t.res}
	cmd := command.New(
		command.WithName(drbdadm),
		command.WithArgs(args),
		command.WithOnStderrLine(func(s string) {
			if strings.Contains(s, "No valid meta data found") {
				hasMeta = false
			}
			if s = strings.TrimSpace(s); s != "" {
				lastStderr = s
			}
		}),
		command.WithLogger(t.log),
		command.WithCommandLogLevel(zerolog.InfoLevel),
		command.WithContext(ctx),
	)
	err := cmd.Run()
	if !hasMeta {
		return false, nil
	}
	if err != nil {
		if lastStderr != "" {
			return false, fmt.Errorf("%s: %w", lastStderr, err)
		}
		return false, err
	}
	return true, nil
}

func (t *T) Role(ctx context.Context) (string, error) {
	args := []string{"role", t.res}
	cmd := command.New(
		command.WithName(drbdadm),
		command.WithArgs(args),
		command.WithBufferedStdout(),
		command.WithContext(ctx),
		command.WithLogger(t.log),
		command.WithCommandLogLevel(zerolog.TraceLevel),
	)
	if b, err := cmd.Output(); err != nil {
		return "", err
	} else {
		s := strings.TrimSpace(string(b))
		switch s {
		case "Primary", "Secondary":
			// drbd9
			return s, nil
		default:
			// drbd8
			l := strings.Split(s, "/")
			if len(l) != 2 {
				return s, fmt.Errorf("unexpected role: %s", s)
			}
			// the second element was the remote role.
			return l[0], nil
		}
	}
}

func (t *T) ConnStates(ctx context.Context) (CStateM, error) {
	conStates := make(CStateM)
	isAttached := true
	cmd := command.New(
		command.WithName(drbdadm),
		command.WithVarArgs("cstate", "-v", t.res),
		command.WithBufferedStdout(),
		command.WithOnStderrLine(func(s string) {
			if strings.Contains(s, "Device minor not allocated") {
				isAttached = false
			}
		}),
		command.WithContext(ctx),
		command.WithLogger(t.log),
		command.WithCommandLogLevel(zerolog.TraceLevel),
	)
	if err := cmd.Run(); err != nil {
		if !isAttached || cmd.ExitCode() == 10 {
			return conStates, nil
		} else {
			return conStates, err
		}
	}
	lines := bytes.Split(cmd.Stdout(), []byte("\n"))
	var idx string
	for _, line := range lines {
		fields := bytes.Fields(line)
		if len(fields) > 1 {
			idx = string(fields[len(fields)-1])
		} else if len(fields) == 1 && idx != "" {
			conStates[idx] = string(fields[0])
			idx = ""
		}
	}
	return conStates, nil
}

func (t *T) ConnState(ctx context.Context, nodeID string) (string, error) {
	cmd := command.New(
		command.WithName(drbdsetup),
		command.WithVarArgs("cstate", t.res, nodeID),
		command.WithBufferedStdout(),
		command.WithContext(ctx),
		command.WithLogger(t.log),
		command.WithCommandLogLevel(zerolog.TraceLevel),
	)
	if err := cmd.Run(); err != nil {
		return "", err
	}
	return strings.TrimSuffix(string(cmd.Stdout()), "\n"), nil
}

func (t *T) DiskStates(ctx context.Context) ([]string, error) {
	args := []string{"dstate", t.res}
	cmd := command.New(
		command.WithName(drbdadm),
		command.WithArgs(args),
		command.WithBufferedStdout(),
		command.WithContext(ctx),
		command.WithLogger(t.log),
		command.WithCommandLogLevel(zerolog.TraceLevel),
	)
	if err := cmd.Run(); err != nil {
		return []string{}, err
	}
	s := strings.TrimSpace(string(cmd.Stdout()))
	return strings.Split(s, "/"), nil
}

func (t *T) Remove() error {
	return nil
}

func (t *T) IsUp() (bool, string, error) {
	return false, "", fmt.Errorf("todo")
}

func (t *T) IsDefined(ctx context.Context) (bool, error) {
	isDefined := true
	cmd := command.New(
		command.WithName(drbdadm),
		command.WithVarArgs("status", t.res),
		command.WithOnStderrLine(func(s string) {
			if strings.Contains(s, "no resources defined") {
				isDefined = false
			}
			if strings.Contains(s, "not defined") {
				isDefined = false
			}
		}),
		command.WithContext(ctx),
		command.WithLogger(t.log),
		command.WithCommandLogLevel(zerolog.TraceLevel),
	)
	err := cmd.Run()
	if !isDefined {
		return false, nil
	}
	if cmd.ExitCode() == 10 {
		// no such resource
		return false, nil
	}
	if err != nil {
		return false, err
	}
	return true, nil
}

// WipeMD executes the `wipe-md` drbd command.
//
// Ignore the exit code `20`:
//
//	Returned when the sub dev is not found.
//	No need to fail, as the sub dev is surely flagged for unprovision too,
//	which will wipe metadata.
//	This situation happens on unprovision on a stopped instance, when drbd
//	is stacked over another (stopped) disk resource.
func (t *T) WipeMD(ctx context.Context) error {
	args := []string{"--", "--force", "wipe-md", t.res}
	cmd := command.New(
		command.WithName(drbdadm),
		command.WithArgs(args),
		command.WithLogger(t.log),
		command.WithCommandLogLevel(zerolog.InfoLevel),
		command.WithStdoutLogLevel(zerolog.InfoLevel),
		command.WithOnStderrLine(func(s string) {
			if s == "" {
				return
			}
			if strings.HasPrefix(s, "Do you ") {
				return
			}
			if strings.HasPrefix(s, "***") {
				return
			}
			t.log.Errorf(s)
		}),
		command.WithIgnoredExitCodes(0, 20),
		command.WithContext(ctx),
	)
	cmd.Cmd().Stdin = strings.NewReader("yes\n")
	return cmd.Run()
}

// ConfigurePeerMultiPrimary sets the allow-two-primaries net-option
// on the specified resource connection (res:peer).
func (t *T) ConfigurePeerMultiPrimary(ctx context.Context, peer string, enabled bool) error {
	if peer == "" {
		return fmt.Errorf("cannot allow two primaries when peer is empty")
	} else if peer == hostname.Hostname() {
		return fmt.Errorf("cannot allow two primaries when peer is localhost")
	}
	var yesOrNo string
	if enabled {
		yesOrNo = "yes"
	} else {
		yesOrNo = "no"
	}
	args := []string{"net-options", "--allow-two-primaries=" + yesOrNo, t.res + ":" + peer}
	newCmd := func() *command.T {
		return command.New(
			command.WithName(drbdadm),
			command.WithArgs(args),
			command.WithLogger(t.log),
			command.WithCommandLogLevel(zerolog.InfoLevel),
			command.WithStdoutLogLevel(zerolog.InfoLevel),
			command.WithStderrLogLevel(zerolog.ErrorLevel),
			command.WithContext(ctx),
		)
	}
	return retry(ctx, newCmd)
}

func (t *T) validateName() error {
	if t.res == "" {
		return fmt.Errorf("name is required")
	}
	if len(t.res) > 32 {
		return fmt.Errorf("device drbd res name is too long, 32 chars max (res name is %s)", t.res)
	}
	return nil
}

func (t *T) Create(disk string, addr string, port int) error {
	return fmt.Errorf("todo")
}

// startConnections establishes a connection for the DRBD resource, managing its state transitions as needed.
// It returns an error if the connection process fails.
func (t *T) StartConnections(ctx context.Context, peers ...string) error {
	states, err := t.ConnStates(ctx)
	if err != nil {
		return err
	}
	c := make(chan error, len(states))
	for nodeID, state := range states {
		if len(peers) > 0 && !slices.Contains(peers, nodeID) {
			c <- nil
			continue
		}
		if state == ConnStateConnecting || state == ConnStateConnected {
			c <- nil
			continue
		}
		go func() {
			c <- t.StartConnection(ctx, nodeID)
		}()
	}
	for range states {
		err = errors.Join(<-c)
	}
	return err
}

// startConnection establishes a connection for the DRBD resource, managing its state transitions as needed.
// It returns an error if the connection process fails.
func (t *T) StartConnection(ctx context.Context, nodeID string) error {
	state, err := t.ConnState(ctx, nodeID)
	if err != nil {
		return err
	}

	t.log.Infof("drbd resource %s node-id %s cstate %s", t.res, nodeID, state)
	switch state {
	case ConnStateConnecting, ConnStateConnected, ConnStateLegacycConnecting:
		// the expected state is reached
		return nil
	case ConnStateUnconnected, ConnStateTimeout, ConnStateBrokenPipe, ConnStateNetworkFailure, ConnStateProtocolError, ConnStateTearDow:
		// Temporary state from C_CONNECTED to C_UNCONNECTED
		_, err = t.WaitConnectingOrConnected(ctx, nodeID)
		return err
	case ConnStateDisconnecting:
		// Temporary state to StandAlone
		t.log.Infof("drbd resource %s node-id %s: wants cstate StandAlone before restart connection", t.res, nodeID)
		if _, err := t.WaitCState(ctx, nodeID, 5*time.Second, ConnStateStandAlone); err != nil {
			return fmt.Errorf("drbd resource %s node-id %s: waiting for cstate StandAlone: %w", t.res, nodeID, err)
		}
		_, err = t.ConnectAndWaitConnectingOrConnected(ctx, nodeID)
		return err
	case ConnStateStandAlone:
		_, err = t.ConnectAndWaitConnectingOrConnected(ctx, nodeID)
		return err
	default:
		return fmt.Errorf("drbd resource %s node-id %s cstate %s unexpected while waiting for %s or %s",
			t.res, nodeID, state, ConnStateConnecting, ConnStateConnected)
	}
}

func (t *T) TryStartConnection(ctx context.Context, nodeID string) error {
	if ok, err := t.IsDefined(ctx); err != nil {
		return err
	} else if !ok {
		t.log.Infof("drbd resource %s is not defined, skipping connection", t.res)
		return nil
	}
	return t.StartConnections(ctx, nodeID)
}

func (t *T) WaitIsDefined(ctx context.Context, timeout time.Duration, target bool) error {
	t.log.Tracef("wait for %s isDefined=%v", t.res, target)
	var state, lastState bool
	ok, err := waitfor.TrueNoErrorCtx(ctx, timeout, waitConnectionStateDelay, func() (bool, error) {
		var err error
		state, err = t.IsDefined(ctx)

		if err != nil {
			return false, err
		}

		if target == state {
			return true, nil
		} else {
			if state != lastState {
				t.log.Infof("wait for %s defined %v, found current defined %v", t.res, target, state)
				lastState = state
			}
			return false, nil
		}
	})
	if err != nil {
		return fmt.Errorf("wait for %s defined %v: %w", t.res, target, err)
	} else if !ok {
		return fmt.Errorf("wait for %s defined %v: timeout, last state was: %v", t.res, target, state)
	}
	t.log.Infof("wait for %s defined %v: succeed", t.res, target)
	return nil

}

func (t *T) WaitCState(ctx context.Context, nodeID string, timeout time.Duration, candidates ...string) (string, error) {
	t.log.Tracef("wait for %s node-id %s cstate in (%s)", t.res, nodeID, strings.Join(candidates, ","))
	var state, lastState string
	ok, err := waitfor.TrueNoErrorCtx(ctx, timeout, waitConnectionStateDelay, func() (bool, error) {
		var err error
		state, err = t.ConnState(ctx, nodeID)

		if err != nil {
			return false, err
		}

		if slices.Contains(candidates, state) {
			return true, nil
		} else {
			if state != lastState {
				t.log.Infof("wait for %s node-id %s cstate in (%s), found current cstate %s", t.res, nodeID, strings.Join(candidates, ","), state)
				lastState = state
			}
			return false, nil
		}
	})
	if err != nil {
		return state, fmt.Errorf("wait for %s node-id %s cstate in (%s): %w",
			t.res, nodeID, strings.Join(candidates, ","), err)
	} else if !ok {
		return state, fmt.Errorf("wait for %s node-id %s cstate in (%s): timeout, last state was: %s",
			t.res, nodeID, strings.Join(candidates, ","), state)
	}
	t.log.Infof("wait for %s node-id %s cstate in (%s): succeed found %s",
		t.res, nodeID, strings.Join(candidates, ","), state)
	return state, nil
}

func (t *T) WaitConnectingOrConnected(ctx context.Context, nodeID string) (string, error) {
	return t.WaitCState(ctx, nodeID, waitConnectingOrConnectedTimeout, ConnStateConnecting, ConnStateConnected)
}

func (t *T) ConnectAndWaitConnectingOrConnected(ctx context.Context, nodeID string) (string, error) {
	if err := t.Connect(ctx, nodeID); err != nil {
		return "", fmt.Errorf("drbd resource %s: connect: %w", t.res, err)
	}
	return t.WaitConnectingOrConnected(ctx, nodeID)
}

// retry runs the command newCmd makes until it does not fail on a device in
// use, for RetryTimeout (see retryOn).
func retry(ctx context.Context, newCmd func() *command.T) error {
	return retryOn(ctx, newCmd, nil, ExitCodeDeviceInUse)
}

// retryOn runs the command that newCmd makes, and runs it again while it
// fails with one of exitCodes, waiting RetryDelay between two attempts,
// until RetryTimeout. It returns the error of the last attempt. When
// onRetry is set, retryOn calls it with the exit code before each new
// attempt.
//
// When ctx is done during the wait, retryOn returns at once. It does not
// run a new attempt: that attempt would fail only on the canceled
// context, and its error would hide what the command said.
//
// Each attempt runs a new command, because a command runs only once: a
// second Run fails with "command: already started", and that error
// would hide the error of the first attempt.
func retryOn(ctx context.Context, newCmd func() *command.T, onRetry func(exitCode int), exitCodes ...int) error {
	if ctx == nil {
		// A nil ctx would make the wait between two attempts panic on
		// ctx.Done(): take it for context.Background(), as util/command does.
		ctx = context.Background()
	}
	limit := time.Now().Add(RetryTimeout)
	for {
		cmd := newCmd()
		err := cmd.Run()
		if err == nil {
			return nil
		}
		exitCode := cmd.ExitCode()
		if !slices.Contains(exitCodes, exitCode) {
			return err
		}
		if time.Now().Add(RetryDelay).After(limit) {
			return err
		}
		if onRetry != nil {
			onRetry(exitCode)
		}
		select {
		case <-ctx.Done():
			return err
		case <-time.After(RetryDelay):
		}
	}
}

func (t *T) ModProbe(ctx context.Context) error {
	if isModProbed {
		return nil
	}
	if file.Exists("/proc/drbd") {
		isModProbed = true
		return nil
	}
	cmd := command.New(
		command.WithName("modprobe"),
		command.WithArgs([]string{"drbd"}),
		command.WithLogger(t.log),
		command.WithCommandLogLevel(zerolog.InfoLevel),
		command.WithStdoutLogLevel(zerolog.InfoLevel),
		command.WithStderrLogLevel(zerolog.ErrorLevel),
		command.WithContext(ctx),
	)
	err := cmd.Run()
	if err != nil {
		return err
	}
	isModProbed = true
	return nil
}

func (t *T) Show(ctx context.Context) (DrbdShow, error) {
	var l []DrbdShow
	cmd := command.New(
		command.WithName(drbdsetup),
		command.WithVarArgs("show", "--json", t.res),
		command.WithBufferedStdout(),
		command.WithContext(ctx),
		command.WithLogger(t.log),
		command.WithCommandLogLevel(zerolog.TraceLevel),
	)
	if b, err := cmd.Output(); err != nil {
		return DrbdShow{}, err
	} else if err := json.Unmarshal(b, &l); err != nil {
		return DrbdShow{}, err
	} else if len(l) == 0 {
		return DrbdShow{}, fmt.Errorf("no drbd resource found")
	}
	return l[0], nil
}

func (t Digest) FreeMinor(exclude []int) (int, error) {
	if exclude == nil {
		exclude = []int{}
	}
	for i := 0; i < MaxDRBD; i++ {
		s := fmt.Sprint(i)
		if _, ok := t.Minors[s]; ok {
			continue
		} else if intsContains(exclude, i) {
			continue
		} else {
			return i, nil
		}
	}
	return 0, fmt.Errorf("no free minor")
}

func (t Digest) FreePort(exclude []int) (int, error) {
	if exclude == nil {
		exclude = []int{}
	}
	for i := MinPort; i < MaxPort; i++ {
		s := fmt.Sprint(i)
		if _, ok := t.Ports[s]; ok {
			continue
		} else if intsContains(exclude, i) {
			continue
		} else {
			return i, nil
		}
	}
	return 0, fmt.Errorf("no free port")
}

func (c *CStateM) String() string {
	var l []string
	for k, v := range *c {
		l = append(l, fmt.Sprintf("%s:%s", k, v))
	}
	return strings.Join(l, ", ")
}

func intsContains(l []int, i int) bool {
	for _, v := range l {
		if v == i {
			return true
		}
	}
	return false
}

func (t *T) withLock(ctx context.Context, f func(context.Context) error, intent string, timeout time.Duration) error {
	return lock.Func(t.lockFile(), timeout, intent, func() error { return f(ctx) })
}

func (t *T) lockFile() string {
	return filepath.Join(rawconfig.Paths.Lock, "drbd-"+t.res+".lock")
}
