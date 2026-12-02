//go:build !keel_lean || keel_prometheus

package deploy

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strconv"
	"strings"

	"github.com/venkymullapudi/keel/internal/ship"
)

func init() {
	registerCheck("prometheus", func(o map[string]string, _ ship.Hooks) (Check, error) {
		if o["max"] == "" && o["min"] == "" {
			return nil, fmt.Errorf("prometheus check needs with.max or with.min")
		}
		for _, k := range []string{"max", "min"} {
			if o[k] != "" {
				if _, err := strconv.ParseFloat(o[k], 64); err != nil {
					return nil, fmt.Errorf("prometheus with.%s=%q is not a number", k, o[k])
				}
			}
		}
		return &promCheck{o}, nil
	})
}

type promCheck struct{ o map[string]string }

// Check runs an instant query. {{percent}} in the query is replaced with the
// current stage's percentage. A query with no data counts as 0.
func (c *promCheck) Check(ctx context.Context, pct int) error {
	q := strings.ReplaceAll(c.o["query"], "{{percent}}", strconv.Itoa(pct))
	u := strings.TrimRight(c.o["url"], "/") + "/api/v1/query?query=" + url.QueryEscape(q)
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, u, nil)
	if err != nil {
		return err
	}
	if c.o["bearer"] != "" {
		req.Header.Set("Authorization", "Bearer "+c.o["bearer"])
	}
	res, err := HTTP.Do(req)
	if err != nil {
		return fmt.Errorf("prometheus: %w", err)
	}
	defer res.Body.Close()
	var doc struct {
		Status string `json:"status"`
		Error  string `json:"error"`
		Data   struct {
			ResultType string          `json:"resultType"`
			Result     json.RawMessage `json:"result"`
		} `json:"data"`
	}
	if err := json.NewDecoder(io.LimitReader(res.Body, 1<<20)).Decode(&doc); err != nil {
		return fmt.Errorf("prometheus: bad response (%s)", res.Status)
	}
	if doc.Status != "success" {
		return fmt.Errorf("prometheus: %s", doc.Error)
	}
	var pair []any // [unix_time, "value"]
	switch doc.Data.ResultType {
	case "scalar":
		_ = json.Unmarshal(doc.Data.Result, &pair)
	case "vector":
		var vec []struct {
			Value []any `json:"value"`
		}
		_ = json.Unmarshal(doc.Data.Result, &vec)
		if len(vec) > 1 {
			return fmt.Errorf("prometheus: query returned %d series; aggregate it to one (e.g. sum(...))", len(vec))
		}
		if len(vec) == 1 {
			pair = vec[0].Value
		}
	default:
		return fmt.Errorf("prometheus: unsupported result type %q", doc.Data.ResultType)
	}
	val := 0.0 // no data (e.g. no errors yet) counts as 0
	if len(pair) == 2 {
		str, _ := pair[1].(string)
		if val, err = strconv.ParseFloat(str, 64); err != nil {
			return fmt.Errorf("prometheus: value %q is not a number", str)
		}
	}
	if m := c.o["max"]; m != "" {
		if lim, _ := strconv.ParseFloat(m, 64); val > lim {
			return fmt.Errorf("prometheus: %s = %g, above max %s", q, val, m)
		}
	}
	if m := c.o["min"]; m != "" {
		if lim, _ := strconv.ParseFloat(m, 64); val < lim {
			return fmt.Errorf("prometheus: %s = %g, below min %s", q, val, m)
		}
	}
	return nil
}
