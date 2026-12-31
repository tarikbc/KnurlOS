package look

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"sync"
	"time"
)

// HealthOf asks each disk with smartctl, all at the same time. A disk that sleeps
// is not woken. To read the temperature can stop some disks from going to sleep,
// so ask only while somebody looks.
func HealthOf(ctx context.Context, disks []Disk) Part[map[string]Health] {
	now := time.Now()
	all := map[string]Health{}
	var mu sync.Mutex
	var wait sync.WaitGroup
	for _, d := range disks {
		if d.Kind == "card" || d.Device == "" {
			continue // a built-in card has no such values
		}
		wait.Go(func() {
			if h, ok := healthOf(ctx, d); ok {
				mu.Lock()
				defer mu.Unlock()
				all[d.ID] = h
			}
		})
	}
	wait.Wait()
	return newPart(now, all, nil)
}

const smartctlSleeps = 3 // we choose this number ourselves, with --nocheck

func healthOf(ctx context.Context, d Disk) (h Health, ok bool) {
	out, number, err := run(ctx, "smartctl", "--json", "--nocheck=standby,3", "--info", "--health", "--attributes", "/dev/"+d.Device)
	if errors.Is(err, context.DeadlineExceeded) || errors.Is(err, context.Canceled) {
		return Health{Problem: Timeout}, true
	}
	if err == nil && number == smartctlSleeps {
		return Health{Asleep: true}, true
	}
	var said struct {
		Support struct {
			Available *bool `json:"available"`
		} `json:"smart_support"`
		Status *struct {
			Passed bool `json:"passed"`
		} `json:"smart_status"`
		Temperature struct {
			Current int `json:"current"`
			Limit   int `json:"op_limit_max"`
			Trip    int `json:"drive_trip"`
		} `json:"temperature"`
		Time struct {
			Hours uint64 `json:"hours"`
		} `json:"power_on_time"`
		ATA struct {
			Table []struct {
				ID  int `json:"id"`
				Raw struct {
					Value uint64 `json:"value"`
				} `json:"raw"`
			} `json:"table"`
		} `json:"ata_smart_attributes"`
		NVMe struct {
			MediaErrors uint64 `json:"media_errors"`
		} `json:"nvme_smart_health_information_log"`
		SCSIDefects uint64 `json:"scsi_grown_defect_list"`
	}
	if err != nil || json.Unmarshal(out, &said) != nil {
		return Health{Problem: Unreadable}, true
	}
	if said.Status == nil && said.Temperature.Current == 0 && len(said.ATA.Table) == 0 {
		// Bit 0: smartctl does not know how to ask this one, for example in some USB cases.
		if number&1 != 0 || said.Support.Available != nil && !*said.Support.Available {
			return Health{}, false
		}
		return Health{Problem: Unreadable}, true
	}

	usual := 70
	if d.Kind == "hdd" {
		usual = 55
	}
	h = Health{
		Failing: said.Status != nil && !said.Status.Passed, Temp: said.Temperature.Current, Hours: said.Time.Hours,
		TempLimit: cmp.Or(said.Temperature.Limit, said.Temperature.Trip, usual),
	}
	var replaced, waiting uint64
	for _, a := range said.ATA.Table {
		switch a.ID {
		case 5:
			replaced = a.Raw.Value
		case 197, 198: // the same parts, seen at two times
			waiting = max(waiting, a.Raw.Value)
		}
	}
	h.Bad = replaced + waiting + said.NVMe.MediaErrors + said.SCSIDefects
	return h, true
}
