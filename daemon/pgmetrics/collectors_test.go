package pgmetrics

import (
	"net/http"
	"net/http/httptest"
	"net/url"
	"regexp"
	"slices"
	"testing"

	"github.com/prometheus/client_golang/prometheus"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// Every series of /metrics/pg is of one collector, or of every scrape, so
// that a scrape asking for all the collectors gets all the series.
func TestEverySeriesIsOfOneCollector(t *testing.T) {
	seen := make(map[*prometheus.Desc]string)
	for _, desc := range alwaysCollected {
		seen[desc] = "always"
	}
	for name, descs := range collectors {
		for _, desc := range descs {
			if other, ok := seen[desc]; ok {
				t.Errorf("%s is of %s and of %s", desc, other, name)
			}
			seen[desc] = name
		}
	}
	for _, desc := range detailDescs {
		assert.Contains(t, seen, desc, "%s is of no collector", desc)
	}
	assert.Len(t, seen, len(detailDescs), "a collector holds a series /metrics/pg does not serve")
}

func TestParseDescFilter(t *testing.T) {
	parse := func(query string) (descFilter, error) {
		q, err := url.ParseQuery(query)
		require.NoError(t, err)
		return parseDescFilter(q)
	}
	f, err := parse("")
	require.NoError(t, err)
	assert.Nil(t, f, "no parameter keeps every series")

	f, err = parse("collect[]=memory&collect[]=tasks")
	require.NoError(t, err)
	for _, desc := range []*prometheus.Desc{memoryCurrentDesc, memoryMaxDesc, tasksDesc, cgroupExistsDesc, collectedAtDesc} {
		assert.True(t, f.keeps(desc), "%s", desc)
	}
	for _, desc := range []*prometheus.Desc{cpuUsageDesc, memoryStatDesc, cpuStatDesc, ioReadBytesDesc} {
		assert.False(t, f.keeps(desc), "%s", desc)
	}

	f, err = parse("exclude[]=memory_stat&exclude[]=cpu_stat")
	require.NoError(t, err)
	for _, desc := range []*prometheus.Desc{memoryStatDesc, memoryStatPagesDesc, cpuStatDesc} {
		assert.False(t, f.keeps(desc), "%s", desc)
	}
	for _, desc := range detailDescs {
		if !slices.Contains([]*prometheus.Desc{memoryStatDesc, memoryStatPagesDesc, cpuStatDesc}, desc) {
			assert.True(t, f.keeps(desc), "%s", desc)
		}
	}

	_, err = parse("collect[]=memory&exclude[]=cpu_stat")
	assert.ErrorContains(t, err, "exclusive")
	_, err = parse("collect[]=mem")
	assert.ErrorContains(t, err, `unknown collector "mem"`)
	_, err = parse("exclude[]=")
	assert.ErrorContains(t, err, `unknown collector ""`)
}

// A scrape gets the series of the collectors it asks for, of the walk and
// of the parts, and the series of every scrape. Asking for both collect[]
// and exclude[], or for a collector not known, is refused.
func TestTheHandlerServesTheCollectorsAskedFor(t *testing.T) {
	m := realTree(t)
	m.registerMetrics()
	t.Cleanup(m.unregisterMetrics)
	get := func(query string) (int, map[string]bool) {
		rec := httptest.NewRecorder()
		Handler().ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/metrics/pg"+query, nil))
		families := make(map[string]bool)
		for _, l := range regexp.MustCompile(`(?m)^(opensvc_pg_[a-z_]+)[{ ]`).FindAllStringSubmatch(rec.Body.String(), -1) {
			families[l[1]] = true
		}
		return rec.Code, families
	}
	code, all := get("")
	require.Equal(t, http.StatusOK, code)
	assert.True(t, all["opensvc_pg_cgroup_memory_stat_bytes"])
	assert.True(t, all["opensvc_pg_cgroup_cpu_stat"])

	code, families := get("?collect[]=memory")
	require.Equal(t, http.StatusOK, code)
	assert.Equal(t, map[string]bool{
		"opensvc_pg_cgroup_exists":               true,
		"opensvc_pg_collected_at_seconds":        true,
		"opensvc_pg_cgroup_memory_current_bytes": true,
		"opensvc_pg_cgroup_memory_max_bytes":     true,
	}, families)

	code, families = get("?exclude[]=memory_stat&exclude[]=cpu_stat")
	require.Equal(t, http.StatusOK, code)
	for name := range all {
		switch name {
		case "opensvc_pg_cgroup_memory_stat_bytes", "opensvc_pg_cgroup_memory_stat_pages", "opensvc_pg_cgroup_cpu_stat":
			assert.False(t, families[name], name)
		default:
			assert.True(t, families[name], name)
		}
	}

	code, _ = get("?collect[]=memory&exclude[]=cpu_stat")
	assert.Equal(t, http.StatusBadRequest, code)
	code, _ = get("?collect[]=mem")
	assert.Equal(t, http.StatusBadRequest, code)
}

// The filter applies to the series of the parts too.
func TestTheFilterAppliesToTheParts(t *testing.T) {
	p := partsTree(t)
	rec := httptest.NewRecorder()
	Handler().ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/metrics/pg?collect[]=tasks&path="+p.String(), nil))
	require.Equal(t, http.StatusOK, rec.Code)
	body := rec.Body.String()
	assert.Contains(t, body, `opensvc_pg_cgroup_exists{namespace="ns1",path="ns1/svc/s1",rid="app#b",scope="resource",subset="g1"} 1`)
	assert.Contains(t, body, `opensvc_pg_collected_at_seconds{collection="parts"}`)
	assert.NotContains(t, body, "opensvc_pg_cgroup_memory_current_bytes")
	assert.NotContains(t, body, "opensvc_pg_cgroup_memory_stat_bytes")
}
