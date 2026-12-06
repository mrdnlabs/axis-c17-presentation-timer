package vapix

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"sort"
	"strconv"
	"strings"
)

// --- speaker-display-notification.v1 (beta) ---------------------------------

const displayBase = "/config/rest/speaker-display-notification/v1"

// DisplayDuration is the notification lifetime; nil in Notification = indefinite.
type DisplayDuration struct {
	Type  string `json:"type"` // repetitions | time | timeCompleteMessage
	Value int    `json:"value"`
}

// Notification is the "simple" notification request.
type Notification struct {
	Message         string           `json:"message"`
	TextColor       string           `json:"textColor"`
	BackgroundColor string           `json:"backgroundColor"`
	TextSize        string           `json:"textSize"`
	ScrollSpeed     int              `json:"scrollSpeed"`
	ScrollDirection string           `json:"scrollDirection,omitempty"`
	Duration        *DisplayDuration `json:"duration,omitempty"`
}

type dcaEnvelope struct {
	Status string          `json:"status"`
	Data   json.RawMessage `json:"data"`
	Error  *struct {
		Code    int    `json:"code"`
		Message string `json:"message"`
	} `json:"error"`
}

func (c *Client) dca(ctx context.Context, method, path string, data any, out any) (*Response, error) {
	var env dcaEnvelope
	r, err := c.JSON(ctx, method, path, map[string]any{"data": data}, &env)
	if err != nil {
		var ve *Error
		if errors.As(err, &ve) {
			var e2 dcaEnvelope
			if json.Unmarshal([]byte(ve.Body), &e2) == nil && e2.Error != nil {
				return r, fmt.Errorf("%s %s: %s (code %d)", method, path, e2.Error.Message, e2.Error.Code)
			}
		}
		return r, err
	}
	if env.Status != "" && env.Status != "success" {
		msg := env.Status
		if env.Error != nil {
			msg = fmt.Sprintf("%s (code %d)", env.Error.Message, env.Error.Code)
		}
		return r, fmt.Errorf("%s %s: %s", method, path, msg)
	}
	if out != nil && len(env.Data) > 0 {
		if err := json.Unmarshal(env.Data, out); err != nil {
			return r, err
		}
	}
	return r, nil
}

// ShowNotification displays text. AXIS OS ≤ 11.10 used PUT for DCA actions,
// so a 405 on POST is retried once with PUT.
func (c *Client) ShowNotification(ctx context.Context, n Notification) (*Response, error) {
	r, err := c.dca(ctx, http.MethodPost, displayBase+"/simple", n, nil)
	if r != nil && r.Status == http.StatusMethodNotAllowed {
		return c.dca(ctx, http.MethodPut, displayBase+"/simple", n, nil)
	}
	return r, err
}

// NotificationActive reports whether a notification is on screen (API v1.1+).
func (c *Client) NotificationActive(ctx context.Context) (bool, error) {
	var env dcaEnvelope
	if _, err := c.JSON(ctx, http.MethodGet, displayBase+"/active", nil, &env); err != nil {
		return false, err
	}
	var active bool
	err := json.Unmarshal(env.Data, &active)
	return active, err
}

// DisplaySettings returns the raw speaker-display-settings document (idle
// screen, brightness, power save).
func (c *Client) DisplaySettings(ctx context.Context) (map[string]any, error) {
	var env dcaEnvelope
	if _, err := c.JSON(ctx, http.MethodGet, "/config/rest/speaker-display-settings/v1", nil, &env); err != nil {
		return nil, err
	}
	var out map[string]any
	err := json.Unmarshal(env.Data, &out)
	return out, err
}

// DisplayBrightness is speaker-display-settings.v1.brightness (levels 1–7; admin).
// manualLevel applies only with adaptiveBrightness off, and the device pauses
// adaptive brightness while a notification is shown.
type DisplayBrightness struct {
	Adaptive    bool `json:"adaptiveBrightness"`
	Manual      int  `json:"manualLevel"`
	MinAdaptive int  `json:"minAdaptiveLevel"`
	MaxAdaptive int  `json:"maxAdaptiveLevel"`
}

const brightnessPath = "/config/rest/speaker-display-settings/v1/brightness"

// GetDisplayBrightness reads the display brightness.
func (c *Client) GetDisplayBrightness(ctx context.Context) (DisplayBrightness, error) {
	var b DisplayBrightness
	var env dcaEnvelope
	if _, err := c.JSON(ctx, http.MethodGet, brightnessPath, nil, &env); err != nil {
		return b, err
	}
	err := json.Unmarshal(env.Data, &b)
	return b, err
}

// SetDisplayBrightness turns adaptive brightness on, or holds a fixed level (1–7).
func (c *Client) SetDisplayBrightness(ctx context.Context, adaptive bool, level int) error {
	data := map[string]any{"adaptiveBrightness": adaptive}
	if !adaptive {
		data["manualLevel"] = level
	}
	_, err := c.dca(ctx, http.MethodPatch, brightnessPath, data, nil)
	return err
}

// StopNotification stops the ongoing notification (device returns to idle).
func (c *Client) StopNotification(ctx context.Context) (*Response, error) {
	r, err := c.dca(ctx, http.MethodPost, displayBase+"/stop", map[string]any{}, nil)
	if r != nil && r.Status == http.StatusMethodNotAllowed {
		return c.dca(ctx, http.MethodPut, displayBase+"/stop", map[string]any{}, nil)
	}
	return r, err
}

// --- siren-and-light.v2 --------------------------------------------------------

const lightBase = "/config/rest/siren-and-light/v2"

// LightPattern is one pattern a function supports (fields per VAPIX docs; any may be null).
type LightPattern struct {
	Pattern          string   `json:"pattern"`
	Colors           []string `json:"colors"`
	DefaultColors    []string `json:"defaultColors"`
	Intensity        []int    `json:"intensity"`
	IntensityLimited []int    `json:"intensityLimited"`
	DefaultIntensity *int     `json:"defaultIntensity"`
	Speed            []int    `json:"speed"`
	DefaultSpeed     *int     `json:"defaultSpeed"`
	Priority         []int    `json:"priority"`
	DefaultPriority  *int     `json:"defaultPriority"`
	MinNbrColors     *int     `json:"minNbrColors"`
	MaxNbrColors     *int     `json:"maxNbrColors"`
}

// LightFunction is a siren-and-light function (e.g. SignalingLED).
type LightFunction struct {
	Function      string            `json:"function"`
	FunctionClass string            `json:"functionClass"`
	PowerMode     string            `json:"powerMode,omitempty"`
	Patterns      []LightPattern    `json:"patterns"`
	Tasks         []json.RawMessage `json:"tasks,omitempty"`
}

// LightFunctions lists functions and their capabilities.
func (c *Client) LightFunctions(ctx context.Context) ([]LightFunction, error) {
	var env dcaEnvelope
	if _, err := c.JSON(ctx, http.MethodGet, lightBase+"/functions", nil, &env); err != nil {
		return nil, err
	}
	var out []LightFunction
	if err := json.Unmarshal(env.Data, &out); err != nil {
		return nil, fmt.Errorf("decoding functions: %w", err)
	}
	return out, nil
}

// LightStart is the body for starting a pattern (duration omitted = continuous).
type LightStart struct {
	Colors    []string `json:"colors,omitempty"`
	Intensity *int     `json:"intensity,omitempty"`
	Speed     *int     `json:"speed,omitempty"`
	Priority  *int     `json:"priority,omitempty"`
}

// StartPattern starts a pattern on a function and returns the task id.
func (c *Client) StartPattern(ctx context.Context, function, pattern string, body LightStart) (string, *Response, error) {
	var out struct {
		TaskID string `json:"taskId"`
	}
	r, err := c.dca(ctx, http.MethodPost, fmt.Sprintf("%s/functions/%s/patterns/%s/start", lightBase, url.PathEscape(function), url.PathEscape(pattern)), body, &out)
	return out.TaskID, r, err
}

// StopTask stops one task; if the device does not expose task stop it falls
// back to stopping the function.
func (c *Client) StopTask(ctx context.Context, function, taskID string) error {
	if taskID != "" {
		r, err := c.dca(ctx, http.MethodPost, fmt.Sprintf("%s/functions/%s/tasks/%s/stop", lightBase, url.PathEscape(function), url.PathEscape(taskID)), map[string]any{}, nil)
		if err == nil || (r != nil && r.Status != http.StatusNotFound && r.Status != http.StatusMethodNotAllowed) {
			return err
		}
	}
	_, err := c.dca(ctx, http.MethodPost, fmt.Sprintf("%s/functions/%s/stop", lightBase, url.PathEscape(function)), map[string]any{}, nil)
	return err
}

// --- media clips ---------------------------------------------------------------

// Clip is a stored media clip.
type Clip struct {
	ID   int    `json:"id"`
	Name string `json:"name"`
	Type string `json:"type,omitempty"`
}

// ParamList fetches param.cgi?action=list&group=... as a key/value map.
func (c *Client) ParamList(ctx context.Context, group string) (map[string]string, error) {
	r, err := c.Get(ctx, "/axis-cgi/param.cgi?action=list&group="+url.QueryEscape(group))
	if err != nil {
		return nil, err
	}
	out := map[string]string{}
	for _, line := range strings.Split(string(r.Body), "\n") {
		k, v, ok := strings.Cut(strings.TrimSpace(line), "=")
		if ok {
			out[k] = v
		}
	}
	return out, nil
}

// Clips lists media clips.
func (c *Client) Clips(ctx context.Context) ([]Clip, error) {
	params, err := c.ParamList(ctx, "MediaClip")
	if err != nil {
		return nil, err
	}
	byID := map[int]*Clip{}
	for k, v := range params {
		rest, ok := strings.CutPrefix(k, "root.MediaClip.M")
		if !ok {
			continue
		}
		num, field, ok := strings.Cut(rest, ".")
		if !ok {
			continue
		}
		id, err := strconv.Atoi(num)
		if err != nil {
			continue
		}
		if byID[id] == nil {
			byID[id] = &Clip{ID: id}
		}
		switch field {
		case "Name":
			byID[id].Name = v
		case "Type":
			byID[id].Type = v
		}
	}
	out := make([]Clip, 0, len(byID))
	for _, c := range byID {
		out = append(out, *c)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].ID < out[j].ID })
	return out, nil
}

// PlayOptions returns Properties.AudioClip.PlayOptions (e.g. volume, repeat).
func (c *Client) PlayOptions(ctx context.Context) ([]string, error) {
	params, err := c.ParamList(ctx, "Properties.AudioClip")
	if err != nil {
		return nil, err
	}
	var out []string
	for _, o := range strings.Split(params["root.Properties.AudioClip.PlayOptions"], ",") {
		if o = strings.TrimSpace(o); o != "" {
			out = append(out, o)
		}
	}
	return out, nil
}

// PlayClip plays a clip; volume (1–1000) is sent only when > 0 and supported.
func (c *Client) PlayClip(ctx context.Context, clip, volume int, volumeSupported bool) (*Response, error) {
	q := url.Values{"action": {"play"}, "clip": {strconv.Itoa(clip)}}
	if volume > 0 && volumeSupported {
		q.Set("volume", strconv.Itoa(volume))
	}
	return c.Get(ctx, "/axis-cgi/mediaclip.cgi?"+q.Encode())
}

// StopClip stops clip playback.
func (c *Client) StopClip(ctx context.Context) (*Response, error) {
	return c.Get(ctx, "/axis-cgi/mediaclip.cgi?action=stop")
}

// --- network time sync -------------------------------------------------------------

// TimeSync is the device's NTP client state (network-time-sync v1).
type TimeSync struct {
	Enabled       bool    `json:"enabled"`
	Synced        bool    `json:"synced"`
	OffsetSeconds float64 `json:"offset_seconds"`
}

// NTPStatus reads /config/rest/network-time-sync/v1.
func (c *Client) NTPStatus(ctx context.Context) (TimeSync, error) {
	var env dcaEnvelope
	if _, err := c.JSON(ctx, http.MethodGet, "/config/rest/network-time-sync/v1", nil, &env); err != nil {
		return TimeSync{}, err
	}
	var d struct {
		NTP struct {
			Client struct {
				Enabled    bool    `json:"enabled"`
				Synced     bool    `json:"synced"`
				TimeOffset float64 `json:"timeOffset"`
			} `json:"client"`
		} `json:"ntp"`
	}
	if err := json.Unmarshal(env.Data, &d); err != nil {
		return TimeSync{}, err
	}
	return TimeSync{Enabled: d.NTP.Client.Enabled, Synced: d.NTP.Client.Synced, OffsetSeconds: d.NTP.Client.TimeOffset}, nil
}

// --- device information / discovery ---------------------------------------------

// DeviceInfo holds identifying properties.
type DeviceInfo struct {
	Model        string `json:"model"`
	FullName     string `json:"full_name"`
	Firmware     string `json:"firmware"`
	Architecture string `json:"architecture,omitempty"`
	Serial       string `json:"serial,omitempty"`
}

// BasicDeviceInfo calls basicdeviceinfo.cgi getAllProperties.
func (c *Client) BasicDeviceInfo(ctx context.Context) (DeviceInfo, error) {
	var out struct {
		Data struct {
			PropertyList map[string]string `json:"propertyList"`
		} `json:"data"`
	}
	_, err := c.JSON(ctx, http.MethodPost, "/axis-cgi/basicdeviceinfo.cgi", map[string]any{"apiVersion": "1.0", "method": "getAllProperties"}, &out)
	p := out.Data.PropertyList
	return DeviceInfo{Model: p["ProdNbr"], FullName: p["ProdFullName"], Firmware: p["Version"], Architecture: p["Architecture"], Serial: p["SerialNumber"]}, err
}

// DiscoverAPIs lists Device Configuration APIs (framework discovery).
func (c *Client) DiscoverAPIs(ctx context.Context) (map[string]json.RawMessage, error) {
	var out map[string]json.RawMessage
	r, err := c.Get(ctx, "/config/discover/apis")
	if err != nil {
		return nil, err
	}
	if err := json.Unmarshal(r.Body, &out); err != nil {
		return nil, err
	}
	if data, ok := out["data"]; ok {
		var inner map[string]json.RawMessage
		if json.Unmarshal(data, &inner) == nil {
			return inner, nil
		}
	}
	return out, nil
}
