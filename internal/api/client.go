// Package api provides the Qobuz API client and related utilities.
// It handles authentication, request signing, and all API interactions.
package api

import (
	"context"
	"crypto/md5"
	"encoding/hex"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"

	"github.com/imroc/req/v3"
)

// API constants for Qobuz service.
const (
	BaseURLProxy  = "https://qobuz.wenqi.icu/api.json/0.2/" // Cloudflare Workers proxy
	BaseURLDirect = "https://www.qobuz.com/api.json/0.2/"   // Direct Qobuz API
	UserAgent     = "Mozilla/5.0 (Windows NT 10.0; Win64; x64; rv:83.0) Gecko/20100101 Firefox/83.0"
)

// Client is the Qobuz API client that handles all API requests.
// It manages authentication state and request signing.
type Client struct {
	ctx         context.Context
	HTTP        *req.Client // HTTP client with configured defaults
	AppID       string      // Application ID obtained from Qobuz web player
	AppSecret   string      // Application secret for request signing
	UserToken   string      // User authentication token
	UseProxy    bool        // Whether to use proxy site (default true)
	currentBase string      // Current base URL in use
	directBase  string      // Direct API base URL used for request-scoped fallback
}

// NewClient creates a new Qobuz API client with the given credentials.
// The client is configured with default headers and base URL.
// By default, it tries the proxy site first.
func NewClient(appID, appSecret string) *Client {
	c := &Client{
		AppID:      appID,
		AppSecret:  appSecret,
		HTTP:       req.NewClient(),
		UseProxy:   true,
		directBase: BaseURLDirect,
	}

	// Start with proxy by default
	c.currentBase = BaseURLProxy
	c.HTTP.SetBaseURL(c.currentBase).
		SetUserAgent(UserAgent).
		SetCommonHeader("X-App-Id", appID).
		SetCommonHeader("Content-Type", "application/json;charset=UTF-8").
		SetRedirectPolicy(func(_ *http.Request, via []*http.Request) error {
			// The media downloader shares this client without the API headers.
			headers := via[0].Header
			if headers.Values("X-App-Id") != nil || headers.Values("X-User-Auth-Token") != nil {
				return http.ErrUseLastResponse
			}
			return nil
		}, req.DefaultRedirectPolicy())

	return c
}

// NewClientDirect creates a client that uses direct Qobuz API without proxy.
func NewClientDirect(appID, appSecret string) *Client {
	c := NewClient(appID, appSecret)
	c.SetUseProxy(false)
	return c
}

// SetUseProxy enables or disables the proxy site.
func (c *Client) SetUseProxy(useProxy bool) {
	c.UseProxy = useProxy
	if useProxy {
		c.currentBase = BaseURLProxy
	} else {
		c.currentBase = BaseURLDirect
	}
	c.HTTP.SetBaseURL(c.currentBase)
}

// SetDirectBaseURL overrides the direct API endpoint, primarily for isolated tests.
func (c *Client) SetDirectBaseURL(baseURL string) {
	c.directBase = strings.TrimRight(baseURL, "/")
}

// GetCurrentBaseURL returns the current API base URL.
func (c *Client) GetCurrentBaseURL() string {
	return c.currentBase
}

// SetProxy configures the HTTP client to use the specified proxy URL.
// Supports http, https, and socks5 schemes.
func (c *Client) SetProxy(proxyURL string) error {
	if proxyURL == "" {
		return nil
	}
	// Validate URL format
	parsed, err := url.Parse(proxyURL)
	if err != nil {
		return fmt.Errorf("invalid proxy URL: %w", err)
	}
	if parsed.Scheme != "http" && parsed.Scheme != "https" && parsed.Scheme != "socks5" {
		return fmt.Errorf("unsupported proxy scheme: %s (use http, https, or socks5)", parsed.Scheme)
	}
	// req/v3 automatically handles http, https, socks5 if the scheme is provided
	c.HTTP.SetProxyURL(proxyURL)
	return nil
}

// SetUserToken sets the user authentication token for subsequent requests.
func (c *Client) SetUserToken(token string) {
	c.UserToken = token
	if token == "" {
		c.HTTP.Headers.Del("X-User-Auth-Token")
		return
	}
	c.HTTP.SetCommonHeader("X-User-Auth-Token", token)
}

func (c *Client) WithContext(ctx context.Context) *Client {
	scoped := *c
	scoped.ctx = ctx
	return &scoped
}

func (c *Client) request() *req.Request {
	return c.HTTP.R().SetContext(c.ctx)
}

// Login performs the user login and stores the UserAuthToken.
// If UseProxy is true, tries proxy first then falls back to direct.
func (c *Client) Login(email, password string) (*LoginResponse, error) {
	return c.login(func(request *req.Request, endpoint string) (*req.Response, error) {
		return request.SetQueryParams(map[string]string{
			"email":    email,
			"password": password,
			"app_id":   c.AppID,
		}).Get(endpoint)
	})
}

func (c *Client) ExchangeOAuthCode(code, privateKey, verifier string) (string, error) {
	const endpoint = "oauth/callback"
	form := map[string]string{"app_id": c.AppID, "code": code, "code_verifier": verifier}
	if privateKey != "" {
		form["private_key"] = privateKey
	}
	transport := c.HTTP.Clone().SetRedirectPolicy(req.NoRedirectPolicy())
	defer transport.GetClient().CloseIdleConnections()
	exchangeURL := strings.TrimRight(c.directBase, "/") + "/" + endpoint
	resp, err := transport.R().SetContext(c.ctx).
		SetHeader("Content-Type", "application/x-www-form-urlencoded").
		SetFormData(form).Post(exchangeURL)
	if err := checkResponse(resp, err, endpoint); err != nil {
		var status *StatusError
		if errors.As(err, &status) {
			status.Message = http.StatusText(status.Code)
			return "", status
		}
		if c.ctx != nil && c.ctx.Err() != nil {
			return "", c.ctx.Err()
		}
		return "", ErrTransient
	}
	var result struct {
		Token         string `json:"token"`
		UserAuthToken string `json:"user_auth_token"`
	}
	if resp.StatusCode != http.StatusOK || resp.UnmarshalJson(&result) != nil {
		return "", invalidResponseError(resp.StatusCode, endpoint, "invalid authorization response")
	}
	token := strings.TrimSpace(result.Token)
	if token == "" {
		token = strings.TrimSpace(result.UserAuthToken)
	}
	if token == "" {
		return "", invalidResponseError(resp.StatusCode, endpoint, "missing user token")
	}
	return token, nil
}

// LoginWithToken validates a user token and refreshes the authenticated session.
func (c *Client) LoginWithToken(token string) (*LoginResponse, error) {
	token = strings.TrimSpace(token)
	if token == "" || strings.ContainsAny(token, "\r\n") {
		return nil, ErrTokenInvalid
	}
	result, err := c.login(func(request *req.Request, endpoint string) (*req.Response, error) {
		return request.SetHeader("X-User-Auth-Token", token).
			SetHeader("Content-Type", "application/x-www-form-urlencoded").
			SetFormData(map[string]string{"extra": "partner"}).
			Post(endpoint)
	})
	if err != nil {
		var statusErr *StatusError
		if errors.As(err, &statusErr) && statusErr.Code == http.StatusUnauthorized {
			if statusErr.Kind == ErrorKindBadCredentials {
				statusErr.Kind = ErrorKindTokenInvalid
				statusErr.Message = "Token sign-in was rejected"
			}
			c.SetUserToken("")
		}
	}
	return result, err
}

func (c *Client) login(send func(*req.Request, string) (*req.Response, error)) (*LoginResponse, error) {
	const endpoint = "user/login"
	transport := c.HTTP.Clone().SetRedirectPolicy(req.NoRedirectPolicy())
	defer transport.GetClient().CloseIdleConnections()
	transport.Headers.Del("X-User-Auth-Token")
	attempt := func(target string) (*req.Response, error) {
		request := transport.R().SetContext(c.ctx).SetHeader("X-App-Id", c.AppID)
		resp, err := send(request, target)
		return resp, checkResponse(resp, err, endpoint)
	}
	resp, err := attempt(endpoint)
	if err != nil && c.UseProxy && c.currentBase == BaseURLProxy && (c.ctx == nil || c.ctx.Err() == nil) && isTransportOrServerError(err) {
		resp, err = attempt(strings.TrimRight(c.directBase, "/") + "/" + endpoint)
	}
	if err != nil {
		return nil, err
	}
	var result LoginResponse
	if resp.StatusCode != http.StatusOK || resp.UnmarshalJson(&result) != nil {
		return nil, invalidResponseError(resp.StatusCode, endpoint, "invalid login response")
	}
	result.UserAuthToken = strings.TrimSpace(result.UserAuthToken)
	if result.UserAuthToken == "" || strings.ContainsAny(result.UserAuthToken, "\r\n") {
		return nil, invalidResponseError(resp.StatusCode, endpoint, "login response did not contain a valid user auth token")
	}

	c.SetUserToken(result.UserAuthToken)

	return &result, nil
}

type SecretStatus int

const (
	SecretStatusUnknown SecretStatus = iota
	SecretStatusValid
	SecretStatusInvalid
)

// ValidateSecret checks if the current AppSecret is valid by testing the API.
// Returns true if the secret works, false otherwise.
func (c *Client) ValidateSecret() bool {
	status, _ := c.ValidateSecretDetailed()
	return status == SecretStatusValid
}

// ValidateSecretDetailed distinguishes a bad signature from auth and transport failures.
func (c *Client) ValidateSecretDetailed() (SecretStatus, error) {
	if c.AppSecret == "" {
		return SecretStatusInvalid, fmt.Errorf("app secret is empty: %w", ErrInvalidSecret)
	}

	// A signed request can return the test track and its playback
	// restrictions without granting access to an audio URL.
	_, err := c.trackFile("5966783", 5)
	if err == nil {
		return SecretStatusValid, nil
	}

	var statusErr *StatusError
	if errors.As(err, &statusErr) {
		switch statusErr.Code {
		case http.StatusForbidden:
			return SecretStatusValid, nil
		case http.StatusUnauthorized:
			if statusErr.Kind == ErrorKindAppIDRejected {
				return SecretStatusUnknown, err
			}
			return SecretStatusValid, nil
		case http.StatusBadRequest:
			if statusErr.Kind == ErrorKindInvalidSecret {
				return SecretStatusInvalid, err
			}
		}
	}
	return SecretStatusUnknown, err
}

// FindValidSecret iterates through potential secrets and finds one that works.
// It validates each secret by attempting to sign a request for a known test track.
// Returns the first valid secret found, or an error if none are valid.
func (c *Client) FindValidSecret(secrets []string) (string, error) {
	for _, sec := range secrets {
		c.AppSecret = sec
		status, err := c.ValidateSecretDetailed()
		if status == SecretStatusValid {
			return sec, nil
		}
		if status == SecretStatusUnknown {
			c.AppSecret = ""
			return "", fmt.Errorf("secret validation was inconclusive: %w", err)
		}
	}

	c.AppSecret = ""
	return "", fmt.Errorf("no valid secret found in provided list: %w", ErrInvalidSecret)
}

// getResult distinguishes empty results from a proxy page or an unrelated JSON object.
func getResult[T any](request *req.Request, endpoint string, valid func(*T) bool) (*T, error) {
	resp, err := request.Get(endpoint)
	if err := checkResponse(resp, err, endpoint); err != nil {
		return nil, err
	}
	var result T
	if resp.StatusCode != http.StatusOK || resp.UnmarshalJson(&result) != nil || !valid(&result) {
		return nil, invalidResponseError(resp.StatusCode, endpoint, "invalid or incomplete response")
	}
	return &result, nil
}

// GetTrackURL retrieves the download URL for a track with the specified quality.
// Quality IDs: 5=MP3, 6=FLAC 16-bit, 7=FLAC 24-bit ≤96kHz, 27=FLAC 24-bit >96kHz.
// This endpoint requires a signed request using the app secret.
func (c *Client) GetTrackURL(trackID string, formatID int) (*TrackURLResponse, error) {
	result, err := c.trackFile(trackID, formatID)
	if err != nil {
		return nil, err
	}
	if result.URL == "" {
		for _, restriction := range result.Restrictions {
			if strings.HasPrefix(restriction.Code, "TrackRestricted") || strings.HasPrefix(restriction.Code, "SampleRestricted") {
				return nil, ErrTrackUnavailable
			}
		}
		return nil, invalidResponseError(http.StatusOK, "track/getFileUrl", "missing media URL")
	}
	info := &TrackURLResponse{URL: result.URL, MimeType: result.MimeType, BitDepth: result.BitDepth, SamplingRate: result.SamplingRate, Sample: result.Sample}
	if result.Duration != nil {
		info.Duration = int(*result.Duration)
	}
	return info, nil
}

// Playback rights and format availability are independent. A format restriction
// can accompany a usable full-length FLAC, and an unavailable track can still
// provide a valid signed response for app verification.
type trackFileResult struct {
	Status       string   `json:"status"`
	Code         int      `json:"code"`
	TrackID      int      `json:"track_id"`
	URL          string   `json:"url"`
	Sample       bool     `json:"sample"`
	MimeType     string   `json:"mime_type"`
	SamplingRate float64  `json:"sampling_rate"`
	BitDepth     int      `json:"bit_depth"`
	Duration     *float64 `json:"duration"`
	Restrictions []struct {
		Code string `json:"code"`
	} `json:"restrictions"`
}

func (c *Client) trackFile(trackID string, formatID int) (*trackFileResult, error) {
	return getResult(c.trackURLRequest(trackID, formatID), "track/getFileUrl", func(result *trackFileResult) bool {
		if strings.EqualFold(result.Status, "error") || result.Code >= 400 ||
			(result.TrackID != 0 && strconv.Itoa(result.TrackID) != trackID) {
			return false
		}
		if result.URL != "" {
			return validMediaURL(result.URL)
		}
		return result.TrackID > 0 && result.Duration != nil && *result.Duration >= 0 && result.Restrictions != nil
	})
}

func validMediaURL(address string) bool {
	target, err := url.Parse(address)
	return err == nil && (target.Scheme == "http" || target.Scheme == "https") && target.Hostname() != ""
}

func (c *Client) trackURLRequest(trackID string, formatID int) *req.Request {
	ts := time.Now().Unix()

	// Build signature: concatenate endpoint, params, timestamp, and secret
	rawSig := fmt.Sprintf("trackgetFileUrlformat_id%dintentstreamtrack_id%s%d%s",
		formatID, trackID, ts, c.AppSecret)

	hash := md5.Sum([]byte(rawSig))
	sig := hex.EncodeToString(hash[:])

	params := map[string]string{
		"request_ts":  strconv.FormatInt(ts, 10),
		"request_sig": sig,
		"track_id":    trackID,
		"format_id":   strconv.Itoa(formatID),
		"intent":      "stream",
	}

	return c.request().SetQueryParams(params)
}

// qualityOrder defines the quality hierarchy from highest to lowest.
// 27=Hi-Res (24-bit >96kHz), 7=24-bit ≤96kHz, 6=16-bit, 5=MP3
var qualityOrder = []int{27, 7, 6, 5}

// GetTrackURLWithFallback tries the requested quality first, then falls back to lower qualities only.
// Returns the first successful TrackURLResponse and the quality ID actually used.
// Example: request 7 → tries 7 → 6 → 5 (never tries 27 which is higher).
func (c *Client) GetTrackURLWithFallback(trackID string, requestedFormatID int) (*TrackURLResponse, int, error) {
	// Find starting index in quality hierarchy
	startIdx := 0
	for i, q := range qualityOrder {
		if q == requestedFormatID {
			startIdx = i
			break
		}
	}

	// If requested quality not in our list, start from it then fall through our list
	var qualities []int
	found := false
	for _, q := range qualityOrder {
		if q == requestedFormatID {
			found = true
		}
	}

	if found {
		// Start from requested quality, only try equal or lower
		qualities = qualityOrder[startIdx:]
	} else {
		// Unknown quality ID: try it first, then all known qualities from highest to lowest
		qualities = append([]int{requestedFormatID}, qualityOrder...)
	}

	var lastErr error
	for _, q := range qualities {
		info, err := c.GetTrackURL(trackID, q)
		if err == nil {
			return info, q, nil
		}
		lastErr = err
		if preventsQualityFallback(err) {
			return nil, 0, err
		}
	}

	return nil, 0, fmt.Errorf("all quality fallbacks failed (tried %v): %w", qualities, lastErr)
}

// GetTrack retrieves metadata for a single track by its ID.
func (c *Client) GetTrack(trackID string) (*TrackMetadata, error) {
	return getResult(c.request().SetQueryParam("track_id", trackID), "track/get", func(result *TrackMetadata) bool {
		return result.ID > 0
	})
}

// GetAlbum retrieves metadata for an album by its ID, including all tracks.
func (c *Client) GetAlbum(albumID string) (*AlbumMetadata, error) {
	page := func(offset int) (*AlbumMetadata, error) {
		r := c.request().SetQueryParam("album_id", albumID)
		if offset > 0 {
			r.SetQueryParam("offset", strconv.Itoa(offset))
		}
		return getResult(r, "album/get", func(result *AlbumMetadata) bool {
			tracks := result.Tracks
			if tracks.Items == nil || tracks.Offset != offset || tracks.Total < 0 {
				return false
			}
			if len(tracks.Items) == 0 {
				return offset == 0 && tracks.Total == 0
			}
			return tracks.Total == 0 || offset+len(tracks.Items) <= tracks.Total
		})
	}
	album, err := page(0)
	if err != nil {
		return nil, err
	}
	for len(album.Tracks.Items) < album.Tracks.Total {
		next, err := page(len(album.Tracks.Items))
		if err != nil {
			return nil, err
		}
		if next.ID != album.ID || next.Tracks.Total != album.Tracks.Total {
			return nil, invalidResponseError(http.StatusOK, "album/get", "album changed during pagination")
		}
		album.Tracks.Items = append(album.Tracks.Items, next.Tracks.Items...)
	}
	return album, nil
}

// SearchAlbums searches for albums matching the given query.
func (c *Client) SearchAlbums(query string, limit int) (*SearchAlbumsResponse, error) {
	request := c.request().SetQueryParams(map[string]string{"query": query, "limit": strconv.Itoa(limit)})
	return getResult(request, "album/search", func(result *SearchAlbumsResponse) bool {
		return result.Albums.Items != nil
	})
}

// SearchTracks searches for tracks matching the given query.
func (c *Client) SearchTracks(query string, limit int) (*SearchTracksResponse, error) {
	request := c.request().SetQueryParams(map[string]string{"query": query, "limit": strconv.Itoa(limit)})
	return getResult(request, "track/search", func(result *SearchTracksResponse) bool {
		return result.Tracks.Items != nil
	})
}

// SearchArtists searches for artists matching the given query.
func (c *Client) SearchArtists(query string, limit int) (*SearchArtistsResponse, error) {
	request := c.request().SetQueryParams(map[string]string{"query": query, "limit": strconv.Itoa(limit)})
	return getResult(request, "artist/search", func(result *SearchArtistsResponse) bool {
		return result.Artists.Items != nil
	})
}

// GetArtistAlbums retrieves an artist's albums by artist ID.
func (c *Client) GetArtistAlbums(artistID string, limit, offset int) (*ArtistAlbumsResponse, error) {
	request := c.request().SetQueryParams(map[string]string{
		"artist_id": artistID,
		"extra":     "albums",
		"limit":     strconv.Itoa(limit),
		"offset":    strconv.Itoa(offset),
	})
	return getResult(request, "artist/get", func(result *ArtistAlbumsResponse) bool {
		return result.Albums.Items != nil
	})
}
