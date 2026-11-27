// Command retention-demo runs the fixed sample from the design document
// offline and prints the retain/delete decisions for both policies. It only
// uses the standard library and the injected fake clock, so it is fully
// deterministic and needs no network or system time zone data.
package main

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"

	"backup-retention-engine/retention"
)

func utc(ts string) time.Time {
	t, err := time.Parse(time.RFC3339, ts)
	if err != nil {
		panic(err)
	}
	return t
}

func keep() map[string]struct{} { return map[string]struct{}{retention.KeepTag: {}} }

func buildSnapshots() []retention.Snapshot {
	lockDeadline := utc("2026-04-01T00:00:00Z")
	return []retention.Snapshot{
		{ID: "s01", Source: "db", TakenAt: utc("2025-12-28T10:00:00Z")},
		{ID: "s02", Source: "db", TakenAt: utc("2025-12-31T17:30:00Z")},
		{ID: "s03", Source: "db", TakenAt: utc("2026-01-04T15:59:00Z")},
		{ID: "s04", Source: "db", TakenAt: utc("2026-01-04T16:00:00Z")},
		{ID: "s05", Source: "db", TakenAt: utc("2026-02-10T08:00:00Z"), Tags: keep()},
		{ID: "s06", Source: "db", TakenAt: utc("2026-02-27T20:00:00Z"), LockUntil: lockDeadline},
		{ID: "s07", Source: "db", TakenAt: utc("2026-02-28T15:59:00Z")},
		{ID: "s08", Source: "db", TakenAt: utc("2026-02-28T16:00:00Z")},
		{ID: "s09", Source: "db", TakenAt: utc("2026-03-05T01:00:00Z")},
		{ID: "s10", Source: "db", TakenAt: utc("2026-03-05T09:00:00Z")},
		{ID: "s11", Source: "db", TakenAt: utc("2026-03-07T12:00:00Z")},
		{ID: "s12", Source: "db", TakenAt: utc("2026-03-09T02:00:00Z")},
		{ID: "s13", Source: "db", TakenAt: utc("2026-03-09T15:30:00Z")},
	}
}

func printPlan(title string, plan retention.PlanResult) {
	fmt.Println(strings.Repeat("-", 72))
	fmt.Println(title)
	fmt.Println(strings.Repeat("-", 72))
	var kept, deleted []string
	for _, d := range plan.Decisions {
		reasons := make([]string, len(d.Reasons))
		for i, r := range d.Reasons {
			reasons[i] = string(r)
		}
		verdict := "DELETE"
		if d.Keep {
			verdict = "KEEP  "
			kept = append(kept, d.SnapshotID)
		} else {
			deleted = append(deleted, d.SnapshotID)
		}
		fmt.Printf("%s %s  source=%-3s reasons=%s\n",
			verdict, d.SnapshotID, d.Source, strings.Join(reasons, ","))
	}
	fmt.Printf("KEPT:    %s\n", strings.Join(kept, ", "))
	fmt.Printf("DELETED: %s\n", strings.Join(deleted, ", "))
	for _, w := range plan.Warnings {
		fmt.Printf("WARN:    %s: %s\n", w.SnapshotID, w.Message)
	}
	fmt.Println()
}

func main() {
	// Local time 2026-03-10T00:00 at UTC+8 == 2026-03-09T16:00Z.
	now := utc("2026-03-09T16:00:00Z")
	cfg := retention.Config{Offset: 8 * time.Hour}
	snaps := buildSnapshots()

	policy1 := retention.Policy{LastN: 2, Days: 3, Weeks: 2, Months: 2, Years: 1}
	plan1, err := retention.Plan(now, snaps, policy1, cfg)
	if err != nil {
		panic(err)
	}
	printPlan("Policy 1: LastN=2 Days=3 Weeks=2 Months=2 Years=1 (UTC+8)", plan1)

	policy2 := retention.Policy{Weeks: 6, Years: 2}
	plan2, err := retention.Plan(now, snaps, policy2, cfg)
	if err != nil {
		panic(err)
	}
	printPlan("Policy 2: Weeks=6 Years=2 (UTC+8)", plan2)

	// Lock-boundary variant: s06's deadline equals now, so its lock is expired.
	expired := buildSnapshots()
	for i := range expired {
		if expired[i].ID == "s06" {
			expired[i].LockUntil = now
		}
	}
	planExpired, err := retention.Plan(now, expired, policy1, cfg)
	if err != nil {
		panic(err)
	}
	printPlan("Variant: s06 lock deadline == now (lock expired)", planExpired)

	// Engine demo: apply policy 1 through the journal-backed engine.
	dir, err := os.MkdirTemp("", "retention-demo-")
	if err != nil {
		panic(err)
	}
	defer os.RemoveAll(dir)
	journal, err := retention.OpenJournal(filepath.Join(dir, "journal.log"))
	if err != nil {
		panic(err)
	}
	store := retention.NewMemoryStore(snaps...)
	engine, err := retention.NewEngine(store, journal, retention.NewFakeClock(now), cfg)
	if err != nil {
		panic(err)
	}
	report, err := engine.Apply(context.Background(), policy1, snaps)
	if err != nil {
		panic(err)
	}
	fmt.Println(strings.Repeat("-", 72))
	fmt.Println("Engine.Apply of policy 1")
	fmt.Println(strings.Repeat("-", 72))
	fmt.Printf("deleted by apply: %s\n", strings.Join(report.Deleted, ", "))
	fmt.Printf("skipped:          %d\n", len(report.Skipped))
	survivors, _ := store.List(context.Background())
	replan, _ := retention.Plan(now, survivors, policy1, cfg)
	fmt.Printf("deletions after re-planning survivors: %d (must be 0)\n",
		len(replan.Deletions()))
	if err := engine.Close(); err != nil {
		panic(err)
	}
}
