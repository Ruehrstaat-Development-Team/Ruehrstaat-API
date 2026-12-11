package main

import (
	"bytes"
	"context"
	"fmt"
	"io"
	"maps"
	"net/http"
	"net/url"
	"os"
	"ruehrstaat-backend/api"
	"ruehrstaat-backend/auth"
	"ruehrstaat-backend/auth/nox"
	"ruehrstaat-backend/cache"
	"ruehrstaat-backend/constants"
	"ruehrstaat-backend/db"
	"ruehrstaat-backend/logging"
	"ruehrstaat-backend/services/commodity"
	"ruehrstaat-backend/services/live"
	"ruehrstaat-backend/services/logistics"
	"ruehrstaat-backend/services/media"
	"ruehrstaat-backend/services/moria"
	"ruehrstaat-backend/services/timetable"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/getsentry/sentry-go"
	sentrygin "github.com/getsentry/sentry-go/gin"
	"github.com/gin-gonic/gin"
	"github.com/google/uuid"
	"github.com/joho/godotenv"
	_ "github.com/joho/godotenv/autoload"
	"github.com/sevenitynet/octanox"
	"github.com/sevenitynet/octanox/hook"
)

var log = logging.Logger{Package: "main"}
var useSentry = false

func main() {
	log.Println("Launching: " + constants.APP_NAME + " v" + constants.APP_VERSION)
	log.Println("Starting up...")

	// load env vars
	err := godotenv.Load(".env")
	if err != nil {
		log.Println("Couldn't load .env file")
	}
	setOctanoxEnvDefaults()

	app, err := setup()
	if err != nil {
		log.Printf("Startup failed: %v", err)
		panic(err)
	}

	// Blocks until SIGINT or SIGTERM, then drains the server and runs the shutdown hooks.
	app.Run()

	log.Println("Shutdown complete")
}

// setOctanoxEnvDefaults keeps existing deployments working without new env vars: octanox reads
// its CORS origins and listen port from its own variables.
func setOctanoxEnvDefaults() {
	if os.Getenv("NOX__CORS_ALLOWED_ORIGINS") == "" {
		// Same parsing the previous CORS middleware used: "*" alone means any origin, otherwise
		// each entry is reduced to scheme://host so a configured path or trailing slash still matches.
		origins := slices.Sorted(maps.Keys(auth.AllowedOriginsFromEnv("CORS_ALLOWED_ORIGINS")))
		if strings.TrimSpace(os.Getenv("CORS_ALLOWED_ORIGINS")) == "*" {
			origins = []string{"*"}
		}
		os.Setenv("NOX__CORS_ALLOWED_ORIGINS", strings.Join(origins, ","))
	}
	if os.Getenv("PORT") == "" {
		os.Setenv("PORT", "8000")
	}
}

func setup() (*octanox.Instance, error) {
	log.Println("Startup phase: sentry")
	sentryEnv := getSentryEnv()
	sentryDSN := os.Getenv("SENTRY_DSN")
	if sentryDSN == "" {
		log.Println("No Sentry DSN provided. Sentry will not be initialized.")
		useSentry = false
	} else {
		samplingRate := 1.0
		if samplingRateStr := os.Getenv("SENTRY_SAMPLING_RATE"); samplingRateStr != "" {
			if parsed, err := strconv.ParseFloat(samplingRateStr, 64); err == nil {
				samplingRate = parsed
			}
		}

		useSentry = true
		if err := sentry.Init(sentry.ClientOptions{
			Dsn:              sentryDSN,
			Environment:      sentryEnv,
			Release:          fmt.Sprintf("v%s", constants.APP_VERSION),
			EnableTracing:    true,
			TracesSampleRate: samplingRate,
			SampleRate:       samplingRate,
		}); err != nil {
			return nil, fmt.Errorf("startup phase sentry: %w", err)
		}
	}
	log.Println("Startup phase complete: sentry")

	log.Println("Startup phase: auth providers")
	if err := auth.InitializeSessions(nox.Audit); err != nil {
		return nil, fmt.Errorf("startup phase auth providers: %w", err)
	}
	log.Println("Startup phase complete: auth providers")

	log.Println("Startup phase: security audit log")
	if err := logging.InitSecurityAuditLog(); err != nil {
		log.Printf("Warning: Failed to initialize security audit log: %v", err)
	}
	log.Println("Startup phase complete: security audit log")

	if err := runStartupPhase("database", db.Initialize); err != nil {
		return nil, err
	}

	log.Println("Startup phase: passkey credential hashes")
	if err := nox.BackfillPasskeyHashes(context.Background(), db.DB); err != nil {
		// Passkeys without a hash still sign in and get it then; the next start tries again.
		log.Printf("Warning: Failed to backfill passkey credential hashes: %v", err)
	} else {
		log.Println("Startup phase complete: passkey credential hashes")
	}

	if err := runStartupPhase("redis", cache.Initialize); err != nil {
		return nil, err
	}

	if err := runStartupPhase("credentials", initializeCredentials); err != nil {
		return nil, err
	}

	if err := runStartupPhase("discord", func() error { return auth.InitializeDiscord(nox.NewStateStore(cache.Redis)) }); err != nil {
		return nil, err
	}

	if err := runStartupPhase("device logins", func() error { return auth.InitializeDeviceLogins(nox.NewStateStore(cache.Redis), nox.Audit) }); err != nil {
		return nil, err
	}

	if err := runStartupPhase("passkeys", initializePasskeys); err != nil {
		return nil, err
	}

	// Live updates (logistics, timetables) reach every API instance through Redis.
	live.StartBridge(context.Background())
	// Pages showing a jumping carrier learn of its departure even when nobody uploads it.
	logistics.StartDepartureWatch(db.DB, timetable.NotifyCarrier)
	// Operations showing a carrier's timetable follow it.
	timetable.RoutesChanged = func(ctx context.Context, ids []uuid.UUID) { logistics.NotifyRoutes(ctx, db.DB, ids...) }
	// Timetables learn of owners who forget to plot the next jump.
	timetable.StartWatch(db.DB)

	log.Println("Startup phase: commodities")
	if err := commodity.Sync(context.Background(), db.DB); err != nil {
		// Lookups still work from the built-in list; only learned commodities are missing.
		log.Printf("Warning: Failed to write the commodity list: %v", err)
	} else {
		log.Println("Startup phase complete: commodities")
	}

	log.Println("Startup phase: media")
	if err := media.Init(os.Getenv("UPLOAD_DIR"), os.Getenv("UPLOAD_MAX_BYTES"), os.Getenv("JWT_IDENTITY_SECRET")); err != nil {
		return nil, fmt.Errorf("startup phase media: %w", err)
	}
	log.Println("Startup phase complete: media")

	if os.Getenv("MORIA_ENABLED") == "true" {
		log.Println("Startup phase: moria")
		moria.InitMoria(os.Getenv("MORIA_URL"), os.Getenv("MORIA_TOKEN"))
		log.Println("Startup phase complete: moria")
	}

	log.Println("Startup phase: http server")
	// octanox's own chain (body deadline, CORS, CSP, request log, recovery) runs first; Sentry
	// and our recovery are added after it so they stay inner and keep the request scope.
	app := octanox.New()
	app.SetShutdownTimeout(5 * time.Second)
	app.ExtraCORSHeaders([]string{"X-RST-User-Id", "X-RST-Token", auth.JournalCommanderHeader}, nil)
	trustedProxies, trustedProxyErr := auth.TrustedProxiesFromEnv()
	if trustedProxyErr != nil {
		return nil, fmt.Errorf("startup phase http server: %w", trustedProxyErr)
	}
	if err := app.Gin.SetTrustedProxies(trustedProxies); err != nil {
		return nil, fmt.Errorf("startup phase http server: %w", err)
	}
	if useSentry {
		app.Gin.Use(sentrygin.New(sentrygin.Options{Repanic: true}))
	}
	app.Gin.Use(recovery())
	app.Gin.Use(errorLogger())

	api.RegisterRoutes(&app.Gin.RouterGroup)
	/*
		if os.Getenv("CRON") == "true" {
			go cron.RunCron()
		} else {
			log.Println("Cron system disabled")
		}*/

	// End open /live streams before the drain so it can finish.
	app.Hook(hook.Hook_Shutdown, func(*octanox.Instance) { live.Close() })
	app.Hook(hook.Hook_AfterShutdown, func(*octanox.Instance) {
		if useSentry {
			sentry.Flush(2 * time.Second)
		}
	})

	log.Println("Startup phase complete: http server")
	return app, nil
}

// initializeCredentials sets up password login and TOTP on Redis. New TOTP secrets are always
// encrypted: without a 32-byte OTP_ENC_KEY (or OTP_ENC_KEY_V2 next to a shorter one) the API
// does not start.
func initializeCredentials() error {
	otpSecrets, err := nox.NewOTPSecretBox()
	if err != nil {
		return err
	}
	return auth.InitializeCredentials(otpSecrets, nox.NewRedisRateLimiter(cache.Redis), nox.NewRedisReplayGuard(cache.Redis), nox.NewStateStore(cache.Redis), nox.Audit)
}

// initializePasskeys sets up passkeys on Redis. New passkeys are always encrypted: without a
// 32-byte FIDO_ENC_KEY (or FIDO_ENC_KEY_V2 next to a shorter one) the API does not start.
func initializePasskeys() error {
	secrets, err := nox.NewFIDOSecretBox()
	if err != nil {
		return err
	}
	return auth.InitializePasskeys(secrets, nox.NewStateStore(cache.Redis), nox.Audit)
}

func runStartupPhase(name string, fn func() error) error {
	log.Printf("Startup phase: %s", name)
	if err := fn(); err != nil {
		return fmt.Errorf("startup phase %s: %w", name, err)
	}
	log.Printf("Startup phase complete: %s", name)
	return nil
}

func getSentryEnv() string {
	env := os.Getenv("SENTRY_ENV")
	if env == "" {
		if gin.Mode() == gin.ReleaseMode {
			env = "production"
		} else {
			env = "development"
		}
	}

	return env
}

func recovery() gin.HandlerFunc {
	return func(c *gin.Context) {
		defer func() {
			if rec := recover(); rec != nil {
				stackTrace := make([]byte, 4096) // 4KB should be sufficient
				length := runtime.Stack(stackTrace, true)
				stackTraceString := string(stackTrace[:length])

				// Use hub from the Gin context
				if hub := sentrygin.GetHubFromContext(c); useSentry && hub != nil {
					hub.WithScope(func(scope *sentry.Scope) {
						scope.SetRequest(sanitizeRequestForSentry(c.Request))
						scope.SetLevel(sentry.LevelFatal) // Setting the level to fatal as it's a panic
						scope.SetContext("panic", sentry.Context{"stacktrace": stackTraceString})

						// Check if the recovered value is an error
						if err, ok := rec.(error); ok {
							// If it is an error, capture it with stack trace
							hub.CaptureException(err)
							if gin.Mode() == gin.DebugMode {
								log.Printf("Panic: %s\n%s", err.Error(), stackTraceString)
							} else {
								log.Printf("Panic: %s", err.Error())
							}
						} else {
							// If it is not an error, capture it as a message along with the stack trace
							errMessage := fmt.Sprintf("Panic: %+v", rec)
							hub.CaptureMessage(errMessage)
							if gin.Mode() == gin.DebugMode {
								log.Printf("%s\n%s", errMessage, stackTraceString)
							} else {
								log.Printf("%s", errMessage)
							}
						}
					})
				} else {
					// If Sentry hub is not present, fall back to standard logging
					if err, ok := rec.(error); ok {
						if gin.Mode() == gin.DebugMode {
							log.Printf("Panic: %s\n%s", err.Error(), stackTraceString)
						} else {
							log.Printf("Panic: %s", err.Error())
						}
					} else {
						if gin.Mode() == gin.DebugMode {
							log.Printf("Panic: %+v\n%s", rec, stackTraceString)
						} else {
							log.Printf("Panic: %+v", rec)
						}
					}
				}

				// Respond with error
				c.JSON(500, gin.H{"error": "Internal Server Error"})
			}
		}()

		c.Next()
	}
}

type responseBodyWriter struct {
	gin.ResponseWriter
	body *bytes.Buffer
}

func (w *responseBodyWriter) Write(b []byte) (int, error) {
	w.body.Write(b)
	return w.ResponseWriter.Write(b)
}

func errorLogger() gin.HandlerFunc {
	return func(c *gin.Context) {
		// Streams stay open for minutes; copying their body would only grow.
		if strings.HasSuffix(c.FullPath(), "/live") {
			c.Next()
			return
		}
		// Replace the existing ResponseWriter with our own
		blw := &responseBodyWriter{body: &bytes.Buffer{}, ResponseWriter: c.Writer}
		c.Writer = blw

		// Process the request
		c.Next()

		statusCode := c.Writer.Status()
		if statusCode >= 400 {
			// Determine the error message
			errorMessage := "Unknown error"
			if len(c.Errors) > 0 {
				errorMessage = c.Errors.String()
			}

			if shouldCaptureSentryEvent(statusCode) {
				if hub := sentrygin.GetHubFromContext(c); useSentry && hub != nil {
					hub.WithScope(func(scope *sentry.Scope) {
						// Set the scope for the current context
						scope.SetRequest(sanitizeRequestForSentry(c.Request))
						scope.SetContext("http_error", sentry.Context{
							"method":     c.Request.Method,
							"url":        requestPathForSentry(c.Request),
							"statusCode": statusCode,
							"userAgent":  c.Request.UserAgent(),
							"clientIP":   c.ClientIP(),
						})

						if user := auth.Extract(c); user != nil {
							scope.SetUser(sentry.User{ID: user.ID.String(), Email: user.Email, IPAddress: c.ClientIP(), Username: user.CmdrName})
						}

						level := sentry.LevelWarning
						if gin.Mode() == gin.DebugMode {
							level = sentry.LevelError
						}
						scope.SetLevel(level)

						// Build and capture the message
						message := fmt.Sprintf(
							"Error %d: %s\nMethod: %s\nPath: %s\nClient IP: %s\nUser Agent: %s\nError Message: %s",
							statusCode,
							c.Request.URL.Path,
							c.Request.Method,
							requestPathForSentry(c.Request),
							c.ClientIP(),
							c.Request.UserAgent(),
							errorMessage,
						)
						hub.CaptureMessage(message)
					})
					return
				}
			}

			log.Printf("Error %d: %s\n", statusCode, errorMessage)
		}
	}
}

func shouldCaptureSentryEvent(statusCode int) bool {
	return statusCode >= 500
}

func sanitizeRequestForSentry(r *http.Request) *http.Request {
	if r == nil {
		return nil
	}

	sanitized := r.Clone(r.Context())
	sanitized.URL = cloneURLWithoutQuery(r.URL)
	sanitized.RequestURI = requestPathForSentry(r)
	sanitized.Header = sanitizeHeadersForSentry(r.Header)
	sanitized.Body = io.NopCloser(strings.NewReader(""))
	sanitized.GetBody = nil
	sanitized.ContentLength = 0
	sanitized.Form = nil
	sanitized.PostForm = nil
	sanitized.MultipartForm = nil

	return sanitized
}

func sanitizeHeadersForSentry(headers http.Header) http.Header {
	if headers == nil {
		return nil
	}

	sanitized := headers.Clone()
	for _, header := range []string{"Authorization", "Cookie", "Set-Cookie", "X-API-Key", "Proxy-Authorization", "X-RST-Token", "X-RST-Client-Secret", "X-RST-Client-Id", "X-RST-User-Id"} {
		sanitized.Del(header)
	}

	return sanitized
}

func requestPathForSentry(r *http.Request) string {
	if r == nil || r.URL == nil {
		return ""
	}

	if r.URL.Path != "" {
		return r.URL.Path
	}

	return "/"
}

func cloneURLWithoutQuery(u *url.URL) *url.URL {
	if u == nil {
		return nil
	}

	clone := *u
	clone.RawQuery = ""
	clone.ForceQuery = false
	clone.Fragment = ""

	return &clone
}
