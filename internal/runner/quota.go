package runner

import "encoding/json"

// Accept only explicit numeric quota metadata. Token counts, context size,
// model text and stderr are not reliable measures of subscription balance.
func reportQuota(line []byte, report func(int)) {
	type bucket struct {
		Used *float64 `json:"used_percent"`
	}
	var event struct {
		Remaining *int                                `json:"remaining_percent"`
		Limits    struct{ Primary, Secondary bucket } `json:"rate_limits"`
		Info      struct {
			Utilization *float64 `json:"utilization"`
		} `json:"rate_limit_info"`
		Params struct {
			Update struct {
				Remaining *int `json:"remaining_percent"`
			}
		}
	}
	if json.Unmarshal(line, &event) != nil {
		return
	}
	n := 101
	for _, x := range []*int{event.Remaining, event.Params.Update.Remaining} {
		if x != nil && *x >= 0 && *x <= 100 {
			n = min(n, *x)
		}
	}
	for _, used := range []*float64{event.Limits.Primary.Used, event.Limits.Secondary.Used} {
		if used != nil && *used >= 0 && *used <= 100 {
			n = min(n, int(100-*used))
		}
	}
	if used := event.Info.Utilization; used != nil && *used >= 0 && *used <= 1 {
		n = min(n, int(100-*used*100))
	}
	if n <= 100 {
		report(n)
	}
}
