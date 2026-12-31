package agentd

import (
	"cmp"
	"net/url"
	"regexp"
	"slices"
	"strings"
	"time"

	"github.com/tofutools/tclaude/pkg/claude/common/db"
)

// A job can target several groups, or a member of several groups. Resolve
// names on each node (IDs are node-local) and count each row at most once
// per ancestor, even when two of its targets are in the same subtree.
type jobGroups struct {
	names       map[int64]string
	parents     map[int64]int64
	memberships map[string][]int64
}

func loadJobGroups(direct bool) (jobGroups, error) {
	index := jobGroups{names: make(map[int64]string), parents: make(map[int64]int64), memberships: make(map[string][]int64)}
	groups, err := db.ListAgentGroups()
	if err != nil {
		return index, err
	}
	ids := make([]int64, 0, len(groups))
	for _, g := range groups {
		ids = append(ids, g.ID)
		index.names[g.ID] = g.Name
		if !direct && g.ParentGroupID != nil {
			index.parents[g.ID] = *g.ParentGroupID
		}
	}
	memberships, err := db.ListAgentGroupMembersBatch(ids)
	if err != nil {
		return index, err
	}
	for id, members := range memberships {
		for _, m := range members {
			index.memberships[m.ConvID] = append(index.memberships[m.ConvID], id)
		}
	}
	return index, nil
}

func (index jobGroups) countTargets(row dashboardJobRow, counts map[string]int, group string) bool {
	seen := map[int64]bool{}
	match := group == ""
	add := func(id int64) {
		for id != 0 && !seen[id] {
			seen[id] = true
			if name := index.names[id]; name != "" {
				counts[name]++
				if name == group {
					match = true
				}
			}
			id = index.parents[id]
		}
	}
	var conv string
	switch {
	case row.Cron != nil:
		if row.Cron.TargetKind == db.CronTargetGroup {
			add(row.Cron.GroupID)
		} else {
			conv = row.Cron.TargetConv
		}
	case row.Order != nil:
		if row.Order.Target.GroupID > 0 {
			add(row.Order.Target.GroupID)
		} else {
			conv = row.Order.Target.Conv
		}
		for _, g := range row.Order.AdditionalGroups {
			add(g.GroupID)
		}
	default:
		conv = row.Export.ConvID
	}
	for _, id := range index.memberships[conv] {
		add(id)
	}
	return match
}

var cronProblem = regexp.MustCompile("denied|failed|error|deadline|feature_disabled|profile_disabled|profile_operator_only")

func jobResult(r dashboardJobRow) string {
	switch {
	case r.Cron != nil:
		switch r.Cron.LastRunStatus {
		case "":
			return "never"
		case "ok", "spawned", "replace_stopped":
			return "success"
		}
		if cronProblem.MatchString(r.Cron.LastRunStatus) {
			return "failed"
		}
	case r.Order != nil:
		e := r.Order.LastEvaluation
		if e == nil {
			return "never"
		}
		if e.Problem {
			return "failed"
		}
		return "evaluated"
	case r.Export.Status == "ready":
		return "success"
	case r.Export.Status == "failed":
		return "failed"
	}
	return "other"
}

func jobMatchesFilters(r dashboardJobRow, params url.Values) bool {
	if result := params.Get("result"); result != "" && jobResult(r) != result {
		return false
	}
	var enabled, operator bool
	var owner string
	switch {
	case r.Cron != nil:
		enabled, operator, owner = r.Cron.Enabled, r.Cron.OperatorAuthored, r.Cron.OwnerConv
	case r.Order != nil:
		enabled, operator, owner = r.Order.Enabled, r.Order.OperatorAuthored, r.Order.OwnerConv
	default:
		if params.Get("state") != "" {
			return false
		}
		owner = r.Export.ConvID
	}
	if state := params.Get("state"); state != "" && state != jobState(enabled) {
		return false
	}
	if operator {
		owner = "operator"
	}
	return params.Get("owner") == "" || params.Get("owner") == owner
}

func jobState(enabled bool) string {
	if enabled {
		return "enabled"
	}
	return "disabled"
}

func firstJobText(values ...string) string {
	for _, s := range values {
		if s != "" {
			return s
		}
	}
	return ""
}

func jobStamp(s string) time.Time {
	t, _ := time.Parse(time.RFC3339Nano, s)
	return t
}

type jobSortValue struct {
	label  string
	number int64
	stamp  time.Time
}

func jobColumn(row dashboardJobRow, col string) jobSortValue {
	var v jobSortValue
	switch col {
	case "kind":
		v.label = row.Kind
	case "id":
		v.number = jobRowID(row)
	default:
		if c := row.Cron; c != nil {
			switch col {
			case "name":
				v.label = c.Name
			case "agent":
				v.label = firstJobText(c.GroupName, c.TargetLabel, c.TargetAgent, c.TargetConv)
			case "status":
				v.label = c.LastRunStatus
			case "when":
				v.stamp = jobStamp(c.LastRunAt)
			case "next":
				if c.Enabled {
					v.stamp = jobStamp(c.NextDueAt)
				}
			case "info":
				v.number = c.IntervalSeconds
				v.label = c.CronExpr
			}
		} else if o := row.Order; o != nil {
			switch col {
			case "name":
				v.label = o.Name
			case "agent":
				v.label = firstJobText(o.Target.GroupName, o.Target.Agent, o.Target.Conv)
			case "status":
				if o.LastEvaluation != nil {
					v.label = o.LastEvaluation.Outcome
				}
			case "when":
				if o.LastEvaluation != nil {
					v.stamp = o.LastEvaluation.At
				} else {
					v.stamp = o.UpdatedAt
				}
			case "info":
				v.label = firstJobText(o.Trigger.Label, o.Trigger.Event)
			}
		} else if e := row.Export; e != nil {
			switch col {
			case "name":
				v.label = firstJobText(e.Title, e.ArtifactName)
			case "agent":
				v.label = firstJobText(e.ConvLabel, e.ConvID)
			case "status":
				v.label = e.Status
			case "when":
				v.stamp = jobStamp(e.CreatedAt)
			case "info":
				v.number = e.ArtifactSize
			}
		}
	}
	v.label = strings.ToLower(v.label)
	return v
}

// Preserve the default activity order for ties. Never-run and unscheduled
// rows belong at the end in either direction.
func sortJobRows(rows []dashboardJobRow, col string, desc bool) {
	switch col {
	case "id", "kind", "agent", "name", "status", "when", "next", "info":
	default:
		return
	}
	// Parse timestamps and fold case once per job, not on every comparison.
	type keyed struct {
		row dashboardJobRow
		key jobSortValue
	}
	values := make([]keyed, len(rows))
	for i, row := range rows {
		values[i] = keyed{row, jobColumn(row, col)}
	}
	slices.SortStableFunc(values, func(a, b keyed) int {
		x, y := a.key, b.key
		if x.stamp.IsZero() != y.stamp.IsZero() {
			if x.stamp.IsZero() {
				return 1
			}
			return -1
		}
		if desc {
			x, y = y, x
		}
		return cmp.Or(x.stamp.Compare(y.stamp), cmp.Compare(x.label, y.label), cmp.Compare(x.number, y.number))
	})
	for i, item := range values {
		rows[i] = item.row
	}
}
