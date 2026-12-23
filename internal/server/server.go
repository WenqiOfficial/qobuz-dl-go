// Package server provides the web server for streaming and API access.
// It uses Echo framework for HTTP handling.
package server

import (
	"errors"
	"net/http"
	"strconv"

	"github.com/WenqiOfficial/qobuz-dl-go/internal/api"
	"github.com/WenqiOfficial/qobuz-dl-go/internal/engine"

	"github.com/labstack/echo/v4"
	"github.com/labstack/echo/v4/middleware"
)

// Start initializes and starts the web server on the specified port.
// It provides endpoints for health checks and audio streaming.
func Start(eng *engine.Engine, port string) error {
	return newServer(eng).Start(":" + port)
}

func newServer(eng *engine.Engine) *echo.Echo {
	e := echo.New()
	e.HideBanner = true

	e.Use(middleware.Logger())
	e.Use(middleware.Recover())
	e.Use(middleware.CORS())

	e.GET("/", func(c echo.Context) error {
		return c.String(http.StatusOK, "Qobuz-DL Go Engine Running")
	})

	e.GET("/stream/:trackID", func(c echo.Context) error {
		trackID := c.Param("trackID")
		if id, err := strconv.ParseUint(trackID, 10, 64); err != nil || id == 0 {
			return c.String(http.StatusBadRequest, "Invalid track ID")
		}
		qualityStr := c.QueryParam("quality")
		quality := 6
		if qualityStr != "" {
			q, err := strconv.Atoi(qualityStr)
			if err != nil || (q != 5 && q != 6 && q != 7 && q != 27) {
				return c.String(http.StatusBadRequest, "Invalid quality")
			}
			quality = q
		}

		// Echo tracks whether any audio has already been sent.
		_, err := eng.StreamTrack(c.Request().Context(), trackID, quality, c.Response(), nil)
		if err != nil {
			if !c.Response().Committed && (errors.Is(err, api.ErrTrackUnavailable) || errors.Is(err, engine.ErrPreviewSkipped)) {
				return c.String(http.StatusForbidden, "Full track unavailable")
			}
			c.Logger().Errorf("Stream error: %v", err)
			if !c.Response().Committed {
				c.Response().Header().Del(echo.HeaderContentType)
				c.Response().Header().Del(echo.HeaderContentLength)
				return c.String(http.StatusBadGateway, "Stream failed")
			}
		}

		return nil
	})

	return e
}
