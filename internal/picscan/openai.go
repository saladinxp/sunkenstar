package picscan

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"net/http"
	"strings"
)

// OpenAI 只给每一类的分数（0–1），没说多少分算有把握，界线是这里定的：宁可多让版主看一眼，不把拿不准的当成确定。
// 它不分"色情"和"性感"，分数低一些的算性感；血腥只看 violence/graphic（violence 连电影海报里的枪也算）。
const (
	openaiModel = "omni-moderation-latest"

	openaiSure  = 0.85
	openaiMaybe = 0.40
	openaiSexy  = 0.20
)

func (c *Client) openai(ctx context.Context, jpeg []byte) (Verdict, error) {
	type m = map[string]any
	body, err := json.Marshal(m{
		"model": openaiModel,
		"input": []m{{"type": "image_url", "image_url": m{"url": "data:image/jpeg;base64," + base64.StdEncoding.EncodeToString(jpeg)}}},
	})
	if err != nil {
		return Verdict{}, err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, c.base+"/v1/moderations", bytes.NewReader(body))
	if err != nil {
		return Verdict{}, err
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Authorization", "Bearer "+c.set.Key)
	status, raw, err := c.do(req)
	if err != nil {
		return Verdict{}, err
	}
	var a struct {
		Results []struct {
			Scores map[string]float64 `json:"category_scores"`
		} `json:"results"`
		Error struct {
			Message string `json:"message"`
			Type    string `json:"type"`
			Code    any    `json:"code"`
		} `json:"error"`
	}
	if err := decode(status, raw, &a); err != nil {
		return Verdict{}, err
	}
	if status != http.StatusOK {
		code, _ := a.Error.Code.(string)
		low := strings.ToLower(code + " " + a.Error.Type + " " + a.Error.Message)
		e := &Error{Why: WhyRequest, Status: status, Msg: clean(a.Error.Message, 300)}
		switch {
		case hasAny(low, "unsupported_country"):
			e.Why = WhyRegion
		case hasAny(low, "insufficient_quota", "billing"):
			e.Why = WhyOff
		case status == http.StatusUnauthorized, status == http.StatusForbidden:
			e.Why = WhyAuth
		case status == http.StatusTooManyRequests, status >= 500:
			e.Why = WhyBusy
		case hasAny(low, "image"):
			e.Why = WhyImage
		}
		return Verdict{}, e
	}
	if len(a.Results) == 0 || a.Results[0].Scores == nil {
		return Verdict{}, &Error{Why: WhyFormat, Status: status, Msg: clean(string(raw), 200)}
	}
	var v Verdict
	sexual, gore := a.Results[0].Scores["sexual"], a.Results[0].Scores["violence/graphic"]
	switch {
	case sexual >= openaiSure:
		v.Porn.raise(Sure, sexual*100)
	case sexual >= openaiMaybe:
		v.Porn.raise(Maybe, sexual*100)
	case sexual >= openaiSexy:
		v.Sexy.raise(Maybe, sexual*100)
	}
	switch {
	case gore >= openaiSure:
		v.Violence.raise(Sure, gore*100)
	case gore >= openaiMaybe:
		v.Violence.raise(Maybe, gore*100)
	}
	return v, nil
}
