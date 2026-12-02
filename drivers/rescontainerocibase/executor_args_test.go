package rescontainerocibase

import (
	"context"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/opensvc/om3/v3/core/naming"
	"github.com/opensvc/om3/v3/core/resource"
	"github.com/opensvc/om3/v3/core/resourceid"
	"github.com/opensvc/om3/v3/drivers/rescontainer"
)

func TestExecutorArg_RunArgsBase(t *testing.T) {
	p := naming.Path{Name: "foo", Kind: naming.KindSvc}

	bt := &BT{
		T: resource.T{ResourceID: &resourceid.T{
			Name: "id1",
		}},
		Path:       p,
		Hostname:   "node1",
		Privileged: true,
		NetNS:      "host",
		RunArgs: []string{
			"-n", "fooX", "--detach", "--privileged",
			"--newOpt1", "newOpt1Value",
			"-h", "nodeX", "--hostname", "nodeY", "--net", "netValue1",
			"--network", "netValue2",
			"-v", "/etc/localtime:/etc/localtime:ro",
			"newOpt2",
		},
	}

	ea := ExecutorArg{
		BT: bt,
	}

	if err := bt.Configure(); err != nil {
		require.NoError(t, err)
	}

	base, err := ea.RunArgsBase(context.Background())
	if err != nil {
		require.NoError(t, err)
	}

	expected := []string{
		"container", "run", "--name", "foo.id1",
		"--hostname", "node1",
		"--privileged",
		"--net", "host",
		"--detach",
		"--newOpt1", "newOpt1Value",
		"-v", "/etc/localtime:/etc/localtime:ro",
		"newOpt2",
	}

	base.DropOptionAndAnyValue("--label")
	base.DropOptionAndAnyValue("-e")

	require.ElementsMatchf(t, expected, base.Get(), "want: %s\ngot:  %s", expected, base.Get())
}

// apparmor_profile runs the container under the profile it names, the one
// run_args sets dropped, its other security options kept; unset, the
// engine picks its default profile.
func TestRunArgsBaseAppArmorProfile(t *testing.T) {
	run := func(profile string) []string {
		bt := &BT{
			T:               resource.T{ResourceID: &resourceid.T{Name: "container#1"}},
			Path:            naming.Path{Name: "foo", Kind: naming.KindSvc},
			AppArmorProfile: profile,
			RunArgs:         []string{"--security-opt", "apparmor=other", "--security-opt=apparmor:another", "--security-opt", "no-new-privileges", "--security-opt=label=disable"},
		}
		require.NoError(t, bt.Configure())
		a, err := (&ExecutorArg{BT: bt}).RunArgsBase(context.Background())
		require.NoError(t, err)
		return a.Get()
	}
	got := strings.Join(run("unconfined"), " ")
	require.Contains(t, got, "--security-opt apparmor=unconfined")
	require.NotContains(t, got, "apparmor=other")
	require.NotContains(t, got, "apparmor:another", "the equals form too")
	require.Contains(t, got, "--security-opt no-new-privileges")
	require.Contains(t, got, "--security-opt=label=disable")

	got = strings.Join(run(""), " ")
	require.Contains(t, got, "--security-opt apparmor=other", "run_args decides without the keyword")
	require.NotContains(t, got, "apparmor=unconfined")
}

// The profile the engine reports the container runs under is read from its
// inspect, docker and podman naming it AppArmorProfile.
func TestInspectAppArmorProfile(t *testing.T) {
	i, err := (&ExecutorArg{}).InspectParser([]byte(`{"Id":"x","AppArmorProfile":"docker-default"}`))
	require.NoError(t, err)
	require.Equal(t, "docker-default", i.AppArmorProfile())
	var none *InspectData
	require.Equal(t, "", none.AppArmorProfile())
}

// Podman stops reading options at the first argument that is not one, so the
// name of the container comes last or the options read as more names.
func TestLogsArgsPutTheContainerNameLast(t *testing.T) {
	ea := &ExecutorArg{BT: &BT{Name: "c1"}}
	require.Equal(t,
		[]string{"container", "logs", "--follow", "--tail", "3", "c1"},
		ea.LogsArgs(true, 3).Get())
	require.Equal(t,
		[]string{"container", "logs", "c1"},
		ea.LogsArgs(false, 0).Get())
}

// The anonymous volumes of a container are removed with it, or each run of a
// task whose image declares a VOLUME leaves one more in the store of the
// engine, where nothing names it any more.
func TestRemoveArgsRemoveTheAnonymousVolumes(t *testing.T) {
	ea := &ExecutorArg{BT: &BT{Name: "c1"}}
	require.Equal(t,
		[]string{"container", "rm", "-v", "c1"},
		ea.RemoveArgs().Get())
}

// A container is given a resolv.conf when a nameserver is named, by the
// cluster or by its dns keyword, and none otherwise: the search list of the
// object alone made a file naming no nameserver, and the container resolved
// no name at all, where the engine gives it the resolver of the host.
func TestResolvConfMount(t *testing.T) {
	newArg := func(dns, dnsExtra []string) (*ExecutorArg, *[]string) {
		var written []string
		bt := &BT{
			T:               resource.T{ResourceID: &resourceid.T{Name: "container#1"}},
			Path:            naming.Path{Namespace: "bug", Name: "dns", Kind: naming.KindSvc},
			ObjectDNSDomain: "bug.svc.demov3",
			DNS:             dns,
			DNSExtra:        dnsExtra,
		}
		ea := &ExecutorArg{
			BT: bt,
			WriteResolvConf: func(resolvConf rescontainer.ResolvConf) (string, error) {
				written = append(written, resolvConf.String())
				return "/var/lib/opensvc/resolv.conf", nil
			},
		}
		return ea, &written
	}

	t.Run("no nameserver", func(t *testing.T) {
		ea, written := newArg(nil, nil)
		mount, err := ea.resolvConfMount()
		require.NoError(t, err)
		require.Empty(t, mount, "the engine resolver is kept")
		require.Empty(t, *written, "nothing is written")
	})

	t.Run("the dns keyword", func(t *testing.T) {
		ea, written := newArg(nil, []string{"127.0.0.53"})
		mount, err := ea.resolvConfMount()
		require.NoError(t, err)
		require.Equal(t, "/var/lib/opensvc/resolv.conf:/etc/resolv.conf:ro", mount)
		require.Len(t, *written, 1)
		require.Contains(t, (*written)[0], "nameserver 127.0.0.53\n")
		require.Contains(t, (*written)[0], "search bug.svc.demov3 svc.demov3 demov3\n")
	})

	t.Run("the cluster dns", func(t *testing.T) {
		ea, written := newArg([]string{"10.29.0.11"}, nil)
		mount, err := ea.resolvConfMount()
		require.NoError(t, err)
		require.NotEmpty(t, mount)
		require.Contains(t, (*written)[0], "nameserver 10.29.0.11\n")
	})
}

// A tmpfs volume_mounts entry is a --tmpfs option of the engine, with its
// options, and no bind mount: nothing of the node, nor of a volume, is
// mounted, and no staging mount is made for it.
func TestTmpfsVolumeMount(t *testing.T) {
	for s, want := range map[string]string{
		"tmpfs:/var/lib/opensvc:size=16m": "/var/lib/opensvc:size=16m",
		"tmpfs:/tmp":                      "/tmp",
		"tmpfs:/tmp:":                     "/tmp",
	} {
		got, err := tmpfsMountArg(s)
		require.NoError(t, err, s)
		require.Equal(t, want, got, s)
	}
	for _, s := range []string{"tmpfs:tmp", "tmpfs:/a:b:c"} {
		_, err := tmpfsMountArg(s)
		require.Error(t, err, s)
	}

	bt := &BT{
		T:            resource.T{ResourceID: &resourceid.T{Name: "id1"}},
		Path:         naming.Path{Name: "foo", Kind: naming.KindSvc},
		VolumeMounts: []string{"tmpfs:/var/lib/opensvc:size=16m"},
	}
	require.NoError(t, bt.Configure())
	mounts, err := bt.Mounts(context.Background())
	require.NoError(t, err)
	require.Empty(t, mounts, "no bind mount")
	ea := &ExecutorArg{BT: bt}
	base, err := ea.RunArgsBase(context.Background())
	require.NoError(t, err)
	require.Contains(t, strings.Join(base.Get(), " "), "--tmpfs /var/lib/opensvc:size=16m")
}

// A container joins the network namespace of the container its netns keyword
// names, else its own: the addresses configured there say its nameservers.
func TestNetNSResource(t *testing.T) {
	bt := &BT{T: resource.T{ResourceID: &resourceid.T{Name: "container#1"}}}
	for netns, want := range map[string]string{
		"container#0": "container#0",
		"":            "container#1",
		"host":        "container#1",
		"none":        "container#1",
		"ip#1":        "container#1",
	} {
		bt.NetNS = netns
		require.Equal(t, want, bt.netnsResource(), netns)
	}
}

// A pull asks the image by its digest alone when it names a tag too, which
// podman before 4 refuses, and as written otherwise: a registry port is not
// a tag, and a name with no registry is left to the engine to resolve.
func TestPullArgsLeaveTheTagOfAPinnedImage(t *testing.T) {
	digest := "@sha256:cf09530b86335b060c68979de56d0cb680a14534374c93c58de7ff7839709c49"
	for image, want := range map[string]string{
		"forge.opensvc.com/opensvc/unbound:1.26.2-1" + digest: "forge.opensvc.com/opensvc/unbound" + digest,
		"forge.opensvc.com/opensvc/unbound" + digest:          "forge.opensvc.com/opensvc/unbound" + digest,
		"registry:5000/opensvc/unbound:1.26" + digest:         "registry:5000/opensvc/unbound" + digest,
		"registry:5000/opensvc/unbound" + digest:              "registry:5000/opensvc/unbound" + digest,
		"unbound:1.26" + digest:                               "unbound" + digest,
		"registry:5000/opensvc/unbound:1.26":                  "registry:5000/opensvc/unbound:1.26",
		"nginx":                                               "nginx",
	} {
		ea := &ExecutorArg{BT: &BT{Image: image}}
		require.Equal(t, []string{"image", "pull", want}, ea.PullArgs().Get(), image)
	}
}
