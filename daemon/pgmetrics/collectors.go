package pgmetrics

import (
	"fmt"
	"net/url"
	"slices"
	"strings"

	"github.com/prometheus/client_golang/prometheus"
)

// collectors are the sets of series a scrape of /metrics/pg can ask for,
// by the collect[] and exclude[] query parameters, as the collectors of
// the node exporter. They follow the cgroup files the series are read
// from. A scrape asking for neither gets them all.
//
// cpu_stat and memory_stat are most of the series, one per line of the
// file, and are the ones to leave out when only the usage is wanted.
var collectors = map[string][]*prometheus.Desc{
	"cpu": {
		cpuUsageDesc, cpuUserUsageDesc, cpuSystemUsageDesc,
		cpuWeightDesc, cpuQuotaDesc, cpuPeriodDesc, cpuCpusDesc,
	},
	"cpu_stat":    {cpuStatDesc},
	"io":          {ioReadBytesDesc, ioWriteBytesDesc, ioReadIOsDesc, ioWriteIOsDesc, blkioWeightDesc},
	"memory":      {memoryCurrentDesc, memoryMaxDesc},
	"memory_stat": {memoryStatDesc, memoryStatPagesDesc},
	"tasks":       {tasksDesc},
}

// alwaysCollected are the series of every scrape: what the cgroups are,
// and when they were read.
var alwaysCollected = []*prometheus.Desc{cgroupExistsDesc, collectedAtDesc}

// descFilter is the set of the descriptors a scrape asked for. The nil
// filter keeps them all.
type descFilter map[*prometheus.Desc]struct{}

func (f descFilter) keeps(desc *prometheus.Desc) bool {
	if f == nil {
		return true
	}
	_, ok := f[desc]
	return ok
}

// collectorNames returns the names of the collectors, sorted.
func collectorNames() []string {
	l := make([]string, 0, len(collectors))
	for name := range collectors {
		l = append(l, name)
	}
	slices.Sort(l)
	return l
}

// parseDescFilter returns the filter of the collect[] or the exclude[]
// query parameters, nil when there is neither. Both, or a collector name
// not known, is an error, as for the node exporter.
func parseDescFilter(q url.Values) (descFilter, error) {
	collect, exclude := q["collect[]"], q["exclude[]"]
	switch {
	case len(collect) > 0 && len(exclude) > 0:
		return nil, fmt.Errorf("collect[] and exclude[] are exclusive")
	case len(collect) == 0 && len(exclude) == 0:
		return nil, nil
	}
	names := collect
	if len(exclude) > 0 {
		names = exclude
	}
	asked := make(map[string]struct{}, len(names))
	for _, name := range names {
		if _, ok := collectors[name]; !ok {
			return nil, fmt.Errorf("unknown collector %q, known: %s", name, strings.Join(collectorNames(), ", "))
		}
		asked[name] = struct{}{}
	}
	f := make(descFilter)
	for _, desc := range alwaysCollected {
		f[desc] = struct{}{}
	}
	for name, descs := range collectors {
		if _, ok := asked[name]; ok != (len(collect) > 0) {
			continue
		}
		for _, desc := range descs {
			f[desc] = struct{}{}
		}
	}
	return f, nil
}

// CheckCollectors returns the error a scrape of /metrics/pg asking for the
// collect and exclude collectors gets, for the api to refuse it first.
func CheckCollectors(collect, exclude []string) error {
	_, err := parseDescFilter(url.Values{"collect[]": collect, "exclude[]": exclude})
	return err
}
