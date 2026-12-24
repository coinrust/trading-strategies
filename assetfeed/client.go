// Package assetfeed reads how much people post about a coin, and how they
// sound, from the AssetFeed API: https://assetfeed.com/market-data/api?utm_source=github&utm_medium=pr&utm_campaign=integrations&utm_content=trading-strategies
//
// grid-trading can use it to stop adding grid levels while the talk about a
// coin is both loud and grumpy. It is off unless config.toml turns it on:
//
//	[option]
//	mood_pause = true
//	mood_coin = "bitcoin"
//
// The API key is read from the ASSETFEED_API_KEY environment variable.
package assetfeed

import (
	"context"
	"encoding/json"
	"fmt"
	"log"
	"net/http"
	"net/url"
	"sort"
	"strings"
	"time"
)

const (
	days       = "7"
	minEarlier = 3   // fewer earlier days than this is no "usual" to compare with
	loudRatio  = 1.2 // posts at least 20% above usual
	grumpyMax  = 40  // the API calls 40 and below bearish
)

// Point is one UTC day of a series. Value is nil when the API has too few posts
// to tell, which is not the same as zero.
type Point struct {
	Date  string   `json:"date"`
	Value *float64 `json:"value"`
}

// Mood is the latest day that has both a post count and a score.
type Mood struct {
	Date  string
	Posts float64 // posts that day
	Usual float64 // average posts of the earlier days
	Score float64 // 0 very bearish, 100 very bullish
}

// LoudAndGrumpy reports whether that day had far more posts than usual and they
// sounded bearish.
func (m Mood) LoudAndGrumpy() bool {
	return m.Usual > 0 && m.Posts >= loudRatio*m.Usual && m.Score <= grumpyMax
}

type Client struct {
	BaseURL    string
	APIKey     string
	HTTPClient *http.Client
}

func NewClient(apiKey string) *Client {
	return &Client{
		BaseURL:    "https://api.assetfeed.com/api/v2",
		APIKey:     apiKey,
		HTTPClient: &http.Client{Timeout: 5 * time.Second},
	}
}

// Chart returns the last week of daily values for a coin, oldest first.
// kind is "mentions" or "index".
func (c *Client) Chart(ctx context.Context, coin, kind string) ([]Point, error) {
	query := url.Values{
		"class":      {"crypto"},
		"identifier": {coin},
		"kind":       {kind},
		"days":       {days},
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet,
		strings.TrimRight(c.BaseURL, "/")+"/get_chart_data?"+query.Encode(), nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("Authorization", "Bearer "+c.APIKey)
	httpClient := c.HTTPClient
	if httpClient == nil {
		httpClient = http.DefaultClient
	}
	resp, err := httpClient.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("assetfeed: status %d", resp.StatusCode)
	}
	var reply struct {
		Success bool `json:"success"`
		Data    struct {
			Series []Point `json:"series"`
		} `json:"data"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&reply); err != nil {
		return nil, fmt.Errorf("assetfeed: %w", err)
	}
	if !reply.Success {
		return nil, fmt.Errorf("assetfeed: request failed")
	}
	series := reply.Data.Series
	sort.Slice(series, func(i, j int) bool { return series[i].Date < series[j].Date })
	return series, nil
}

// Mood looks at the latest day the API has for coin, which may be a day or two
// old. ok is false when there is not enough data to say anything.
func (c *Client) Mood(ctx context.Context, coin string) (mood Mood, ok bool, err error) {
	mentions, err := c.Chart(ctx, coin, "mentions")
	if err != nil {
		return Mood{}, false, err
	}
	index, err := c.Chart(ctx, coin, "index")
	if err != nil {
		return Mood{}, false, err
	}
	scores := map[string]float64{}
	for _, p := range index {
		if p.Value != nil {
			scores[p.Date] = *p.Value
		}
	}
	for i := len(mentions) - 1; i >= 0; i-- {
		p := mentions[i]
		score, scored := scores[p.Date]
		if p.Value == nil || !scored {
			continue
		}
		sum, n := 0.0, 0
		for _, earlier := range mentions[:i] {
			if earlier.Value != nil {
				sum += *earlier.Value
				n++
			}
		}
		if n < minEarlier {
			break
		}
		return Mood{Date: p.Date, Posts: *p.Value, Usual: sum / float64(n), Score: score}, true, nil
	}
	return Mood{}, false, nil
}

// Gate remembers the answer, so a strategy can ask on every tick.
type Gate struct {
	client *Client
	coin   string
	now    func() time.Time
	next   time.Time
	paused bool
}

func NewGate(client *Client, coin string) *Gate {
	return &Gate{client: client, coin: coin, now: time.Now}
}

// Paused reports whether the latest day was loud and grumpy. The data is daily,
// so it is read once a day. If it cannot be read, Paused is false and the next
// try is an hour later.
func (g *Gate) Paused() bool {
	now := g.now()
	if now.Before(g.next) {
		return g.paused
	}
	mood, ok, err := g.client.Mood(context.Background(), g.coin)
	if err != nil {
		log.Printf("%v; not pausing", err)
		g.paused, g.next = false, now.Add(time.Hour)
		return false
	}
	g.paused, g.next = ok && mood.LoudAndGrumpy(), now.Add(24*time.Hour)
	if ok {
		log.Printf("assetfeed: %s on %s: %.0f posts (usual %.0f), score %.0f, pause=%v",
			g.coin, mood.Date, mood.Posts, mood.Usual, mood.Score, g.paused)
	} else {
		log.Printf("assetfeed: not enough data for %s; not pausing", g.coin)
	}
	return g.paused
}
