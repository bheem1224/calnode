package gcal

import (
	"context"
	"crypto/aes"
	"crypto/cipher"
	"crypto/rand"
	"database/sql"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"time"

	"golang.org/x/oauth2"
	"golang.org/x/oauth2/google"

	"github.com/calnode/calnode/internal/calendar"
	"github.com/calnode/calnode/internal/connstore"
	"github.com/calnode/calnode/internal/identityprovider"
	"github.com/calnode/calnode/internal/oauthstore"
	"github.com/calnode/calnode/internal/providerhttp"
	"github.com/calnode/calnode/internal/secret"
	"github.com/calnode/calnode/internal/uid"
)

// Client implements calendar.Provider for Google Calendar.
var _ calendar.Provider = (*Client)(nil)

// Name identifies this provider in the calendar_connections table.
func (c *Client) Name() string { return "google" }

// InvitesGuests is true: Google emails guests its own invite (sendUpdates=all),
// so Calnode must not also attach an .ics (it would duplicate).
func (c *Client) InvitesGuests() bool { return true }

// Client manages Google Calendar OAuth tokens and API access.
type Client struct {
	requests     *providerhttp.Manager
	config       *oauth2.Config
	providerID   string
	pkceVerifier string
	key          [32]byte
	db           *sql.DB
	logger       *slog.Logger
	apiBase      string // base URL for Calendar API; overridable in tests
}

// New creates a Client. encKeyHex is the 64-char hex AES-256 encryption key.
func New(db *sql.DB, clientID, clientSecret, redirectURL, encKeyHex string) (*Client, error) {
	b, err := hex.DecodeString(encKeyHex)
	if err != nil || len(b) != 32 {
		return nil, fmt.Errorf("gcal: invalid encryption key")
	}
	var key [32]byte
	copy(key[:], b)
	return &Client{
		config: &oauth2.Config{
			ClientID:     clientID,
			ClientSecret: clientSecret,
			Endpoint:     google.Endpoint,
			RedirectURL:  redirectURL,
			Scopes:       []string{"https://www.googleapis.com/auth/calendar"},
		},
		key:      key,
		requests: providerhttp.ForDB(db),
		db:       db,
		logger:   slog.Default(),
		apiBase:  "https://www.googleapis.com/calendar/v3",
	}, nil
}

// WithProvider returns a separate OAuth app client for a new connection.
func (c *Client) WithProvider(id string) *Client { clone := *c; clone.providerID = id; return &clone }

func (c *Client) WithPKCE(verifier string) *Client {
	clone := *c
	clone.pkceVerifier = verifier
	return &clone
}

// AuthURL returns the Google OAuth consent page URL with the given state value.
func (c *Client) AuthURL(state string) string {
	options := []oauth2.AuthCodeOption{oauth2.AccessTypeOffline, oauth2.ApprovalForce}
	if c.pkceVerifier != "" {
		options = append(options, oauth2.S256ChallengeOption(c.pkceVerifier))
	}
	return c.config.AuthCodeURL(state, options...)
}

// EncryptState encrypts userID into an opaque, URL-safe string for use as the
// OAuth state parameter, preventing CSRF without server-side state storage.
func (c *Client) EncryptState(userID string) (string, error) {
	return c.encryptEncoding([]byte(userID), base64.URLEncoding)
}

// DecryptState reverses EncryptState and returns the original userID.
func (c *Client) DecryptState(state string) (string, error) {
	b, err := c.decryptEncoding(state, base64.URLEncoding)
	return string(b), err
}

// Exchange converts an auth code into OAuth tokens and persists them for userID. Captures the
// connected account's email so a user can connect several Google accounts (each a distinct
// row); re-connecting the same account updates its row rather than duplicating it.
func (c *Client) Exchange(ctx context.Context, userID, code, calendarID string) error {
	options := []oauth2.AuthCodeOption{}
	if c.pkceVerifier != "" {
		options = append(options, oauth2.VerifierOption(c.pkceVerifier))
	}
	app := providerhttp.Key("google", c.config.ClientID, c.config.Endpoint.TokenURL)
	tokenHTTP := providerhttp.ForDB(c.db).Coordinate(&http.Client{Timeout: 15 * time.Second}, app, providerhttp.Key(app, "connect"))
	tokenCtx := context.WithValue(ctx, oauth2.HTTPClient, tokenHTTP)
	tok, err := c.config.Exchange(tokenCtx, code, options...)
	if err != nil {
		return fmt.Errorf("gcal: token exchange: %w", err)
	}
	if calendarID == "" {
		calendarID = "primary"
	}
	email, err := c.fetchAccountEmail(ctx, tok)
	if err != nil {
		return err
	}
	return c.saveToken(ctx, userID, calendarID, email, tok)
}

// fetchAccountEmail returns the connected account's email — the primary calendar's id is the
// account email. Refuse an unidentified connection rather than overwriting another
// account's empty identity when a transient provider failure hides its email.
func (c *Client) fetchAccountEmail(ctx context.Context, tok *oauth2.Token) (string, error) {
	hc := oauth2.NewClient(ctx, c.config.TokenSource(ctx, tok))
	manager := c.requests
	if manager == nil {
		manager = providerhttp.Default
	}
	app := providerhttp.Key("google", c.config.ClientID, c.config.Endpoint.TokenURL)
	hc = manager.Coordinate(hc, app, providerhttp.Key(app, "connect"))
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, c.apiBase+"/calendars/primary", nil)
	if err != nil {
		return "", err
	}
	resp, err := hc.Do(req)
	if err != nil {
		return "", err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return "", providerhttp.Error(resp, "gcal: identify connected account")
	}
	var out struct {
		ID string `json:"id"`
	}
	if json.NewDecoder(resp.Body).Decode(&out) != nil || out.ID == "" {
		return "", fmt.Errorf("gcal: connected account identity unavailable; retry connecting")
	}
	return out.ID, nil
}

// Connected reports whether userID has an active Google Calendar connection.
func (c *Client) Connected(ctx context.Context, userID string) (bool, error) {
	var n int
	err := c.db.QueryRowContext(ctx,
		`SELECT COUNT(*) FROM calendar_connections WHERE user_id = ? AND provider = 'google'`,
		userID).Scan(&n)
	return n > 0, err
}

// Disconnect removes all Google Calendar connections for userID.
func (c *Client) Disconnect(ctx context.Context, userID string) error {
	_, err := c.db.ExecContext(ctx,
		`DELETE FROM calendar_connections WHERE user_id = ? AND provider = 'google'`,
		userID)
	return err
}

// buildClient turns one connection row's encrypted tokens into an authorized *http.Client
// whose refreshes persist back to that same account's row (keyed by accountEmail).
func (c *Client) buildClient(ctx context.Context, userID, accessEnc, refreshEnc, calID, expiryStr, accountEmail string) (*http.Client, error) {
	cfg, providerID, err := identityprovider.CalendarConfig(ctx, c.db, c.key, "google", userID, accountEmail, accessEnc, c.config)
	if err != nil {
		// A concurrent coordinated refresh may have replaced the snapshot above.
		var latest string
		if e := c.db.QueryRowContext(ctx, `SELECT access_token_enc FROM calendar_connections WHERE user_id=? AND provider=? AND account_email=?`, userID, "google", accountEmail).Scan(&latest); e != nil {
			return nil, err
		}
		cfg, providerID, err = identityprovider.CalendarConfig(ctx, c.db, c.key, "google", userID, accountEmail, latest, c.config)
		if err != nil {
			return nil, err
		}
	}
	manager := c.requests
	if manager == nil {
		manager = providerhttp.Default
	}
	return oauthstore.BoundClient(ctx, c.db, c.key, "google", userID, accountEmail, providerID, cfg, manager), nil
}

// httpClient returns an authorized *http.Client and the calendarID for one matching
// connection (LIMIT 1). Filters by check_conflicts/is_destination (-1 means any). Returns
// (nil, "", nil) when no matching connection exists. Used for the single destination write.
func (c *Client) httpClient(ctx context.Context, userID string, checkConflicts, isDestination int) (*http.Client, string, error) {
	q := `SELECT access_token_enc, COALESCE(refresh_token_enc,''), calendar_id, COALESCE(expiry_at,''), COALESCE(account_email,'')
	      FROM calendar_connections
	      WHERE user_id = ? AND provider = 'google'`
	args := []any{userID}
	frag, fragArgs := connstore.WhereClause(checkConflicts, isDestination)
	q += frag + " LIMIT 1"
	args = append(args, fragArgs...)

	var accessEnc, refreshEnc, calID, expiryStr, accountEmail string
	err := c.db.QueryRowContext(ctx, q, args...).Scan(&accessEnc, &refreshEnc, &calID, &expiryStr, &accountEmail)
	if err == sql.ErrNoRows {
		return nil, "", nil
	}
	if err != nil {
		return nil, "", fmt.Errorf("gcal: load connection: %w", err)
	}

	// The connections row only ever holds the account's default calendar ("primary"). If
	// the user picked a specific calendar inside this account, that is the write target.
	if isDestination == 1 {
		if subCal, ok, sErr := connstore.DestinationCalendarID(ctx, c.db, userID, "google", accountEmail); sErr != nil {
			return nil, "", sErr
		} else if ok {
			calID = subCal
		}
	}
	hc, err := c.buildClient(ctx, userID, accessEnc, refreshEnc, calID, expiryStr, accountEmail)
	if err != nil {
		return nil, "", err
	}
	return hc, calID, nil
}

// fbConn is one conflict-check connection's authorized client + the calendar ids to check
// (the account's selected sub-calendars, or its single bound calendar when unselected).
type fbConn struct {
	hc       *http.Client
	calIDs   []string
	holidays []string
}

func (c *Client) freeBusyConnections(ctx context.Context, userID string) ([]fbConn, error) {
	rows, err := c.db.QueryContext(ctx, `
		SELECT access_token_enc, COALESCE(refresh_token_enc,''), calendar_id, COALESCE(expiry_at,''), COALESCE(account_email,'')
		FROM calendar_connections
		WHERE user_id = ? AND provider = 'google' AND check_conflicts = 1`, userID)
	if err != nil {
		return nil, fmt.Errorf("gcal: load freebusy connections: %w", err)
	}
	type rowData struct{ accessEnc, refreshEnc, calID, expiryStr, accountEmail string }
	var data []rowData
	for rows.Next() {
		var d rowData
		if err := rows.Scan(&d.accessEnc, &d.refreshEnc, &d.calID, &d.expiryStr, &d.accountEmail); err != nil {
			rows.Close() // #nosec G104 -- already returning the scan error; nothing more actionable
			return nil, fmt.Errorf("gcal: scan freebusy connection: %w", err)
		}
		data = append(data, d)
	}
	rows.Close() // #nosec G104 -- rows already fully consumed above; nothing actionable on close error
	if err := rows.Err(); err != nil {
		return nil, err
	}
	// Resolve selections + build clients after the cursor is closed: ConflictCalendarIDs runs
	// its own query, which would deadlock the single-connection pool against an open cursor.
	var conns []fbConn
	for _, d := range data {
		selected, err := calendar.ConflictCalendars(ctx, c.db, "google", userID, d.accountEmail, d.calID)
		if err != nil {
			return nil, fmt.Errorf("gcal: resolve conflict calendars: %w", err)
		}
		if len(selected) == 0 {
			continue // account fully deselected
		}
		var calIDs, holidays []string
		for _, cal := range selected {
			if cal.Holiday {
				holidays = append(holidays, cal.ID)
			} else {
				calIDs = append(calIDs, cal.ID)
			}
		}
		hc, err := c.buildClient(ctx, userID, d.accessEnc, d.refreshEnc, d.calID, d.expiryStr, d.accountEmail)
		if err != nil {
			return nil, fmt.Errorf("gcal: load conflict calendar credentials: %w", err)
		}
		conns = append(conns, fbConn{hc: hc, calIDs: calIDs, holidays: holidays})
	}
	return conns, nil
}

// DestinationClient returns an authorized http.Client for writing events
// (is_destination = 1). Returns (nil, "", nil) if no such connection exists.
func (c *Client) DestinationClient(ctx context.Context, userID string) (*http.Client, string, error) {
	return c.httpClient(ctx, userID, -1, 1)
}

// HasDestination reports whether userID has a destination calendar connection
// (somewhere to write events). Used by the reconciler to skip hosts who can
// never get a calendar event, avoiding pointless retries.
func (c *Client) HasDestination(ctx context.Context, userID string) (bool, error) {
	var x int
	err := c.db.QueryRowContext(ctx,
		`SELECT 1 FROM calendar_connections WHERE user_id = ? AND provider = 'google' AND is_destination = 1 LIMIT 1`,
		userID).Scan(&x)
	if err == sql.ErrNoRows {
		return false, nil
	}
	return err == nil, err
}

// saveToken encrypts and upserts an OAuth token for ONE Google account (keyed by
// accountEmail), so a user can connect several. Replaces only that account's row (a refresh of
// one account never touches another). On a new connection: check_conflicts=1, and it becomes
// the destination only if the user has none yet. On a refresh (row already exists): the
// existing check_conflicts/is_destination flags are preserved.
func (c *Client) saveToken(ctx context.Context, userID, calID, accountEmail string, tok *oauth2.Token) error {
	return c.saveTokenBound(ctx, userID, calID, accountEmail, tok, false)
}
func (c *Client) saveTokenBound(ctx context.Context, userID, calID, accountEmail string, tok *oauth2.Token, refresh bool) error {
	accessEnc, err := c.encrypt([]byte(tok.AccessToken))
	if err != nil {
		return err
	}
	var refreshEnc string
	if tok.RefreshToken != "" {
		refreshEnc, err = c.encrypt([]byte(tok.RefreshToken))
		if err != nil {
			return err
		}
	}

	now := time.Now().UTC().Format(time.RFC3339Nano)
	var expiryStr string
	if !tok.Expiry.IsZero() {
		expiryStr = tok.Expiry.UTC().Format(time.RFC3339)
	}

	tx, err := c.db.BeginTx(ctx, nil)
	if err != nil {
		return fmt.Errorf("gcal: save token begin: %w", err)
	}
	defer tx.Rollback() //nolint:errcheck

	if refresh {
		if err := identityprovider.CheckRefreshBinding(ctx, tx, userID, "google", accountEmail, c.providerID); err != nil {
			return err
		}
	}

	checkConflicts, isDest, _, err := connstore.ResolveFlags(ctx, tx, userID, "google", accountEmail)
	if err != nil {
		return fmt.Errorf("gcal: save token: %w", err)
	}

	if _, err := tx.ExecContext(ctx,
		`DELETE FROM calendar_connections WHERE user_id = ? AND provider = 'google' AND account_email = ?`,
		userID, accountEmail); err != nil {
		return fmt.Errorf("gcal: save token delete: %w", err)
	}
	if _, err := tx.ExecContext(ctx, `
		INSERT INTO calendar_connections
		    (id, user_id, provider, account_email, access_token_enc, refresh_token_enc, calendar_id,
		     check_conflicts, is_destination, expiry_at, created_at,oauth_provider_id)
		VALUES (?, ?, 'google', ?, ?, ?, ?, ?, ?, ?, ?,?)`,
		uid.New(), userID, accountEmail, accessEnc, refreshEnc, calID, checkConflicts, isDest, expiryStr, now, c.providerID); err != nil {
		return fmt.Errorf("gcal: save token insert: %w", err)
	}
	return tx.Commit()
}

// ----- AES-GCM helpers -----

// encrypt/decrypt (token storage, StdEncoding) delegate to the shared internal/secret
// package — same AES-256-GCM/nonce-prepended/base64.StdEncoding scheme, so existing
// stored tokens keep decrypting unchanged. encryptEncoding/decryptEncoding below are
// kept only for EncryptState/DecryptState (OAuth CSRF state, base64.URLEncoding),
// which secret.Encrypt/Decrypt doesn't support.
func (c *Client) encrypt(plaintext []byte) (string, error) {
	return secret.Encrypt(c.key, string(plaintext))
}

func (c *Client) decrypt(ciphertext string) ([]byte, error) {
	s, err := secret.Decrypt(c.key, ciphertext)
	return []byte(s), err
}

func (c *Client) encryptEncoding(plaintext []byte, enc *base64.Encoding) (string, error) {
	block, err := aes.NewCipher(c.key[:])
	if err != nil {
		return "", fmt.Errorf("gcal: cipher: %w", err)
	}
	gcm, err := cipher.NewGCM(block)
	if err != nil {
		return "", fmt.Errorf("gcal: gcm: %w", err)
	}
	nonce := make([]byte, gcm.NonceSize())
	if _, err := io.ReadFull(rand.Reader, nonce); err != nil {
		return "", fmt.Errorf("gcal: nonce: %w", err)
	}
	sealed := gcm.Seal(nonce, nonce, plaintext, nil)
	return enc.EncodeToString(sealed), nil
}

func (c *Client) decryptEncoding(ciphertext string, enc *base64.Encoding) ([]byte, error) {
	b, err := enc.DecodeString(ciphertext)
	if err != nil {
		return nil, fmt.Errorf("gcal: base64 decode: %w", err)
	}
	block, err := aes.NewCipher(c.key[:])
	if err != nil {
		return nil, fmt.Errorf("gcal: cipher: %w", err)
	}
	gcm, err := cipher.NewGCM(block)
	if err != nil {
		return nil, fmt.Errorf("gcal: gcm: %w", err)
	}
	ns := gcm.NonceSize()
	if len(b) < ns {
		return nil, fmt.Errorf("gcal: ciphertext too short")
	}
	plain, err := gcm.Open(nil, b[:ns], b[ns:], nil)
	if err != nil {
		return nil, fmt.Errorf("gcal: decrypt: %w", err)
	}
	return plain, nil
}

// clientForCalendar resolves the owning account before loading credentials. A
// per-event override or stored booking calendar must not use another account's token.
func (c *Client) clientForCalendar(ctx context.Context, userID, reference string) (*http.Client, string, error) {
	if reference == "" {
		return c.DestinationClient(ctx, userID)
	}
	provider, actualCalendar, email, err := connstore.CalendarTarget(ctx, c.db, userID, reference)
	if err == sql.ErrNoRows && !connstore.IsCalendarReference(reference) {
		return c.DestinationClient(ctx, userID)
	}
	if err == nil && provider != "google" {
		err = fmt.Errorf("calendar provider mismatch")
	}
	if err != nil {
		return nil, "", err
	}
	var access, refresh, storedCalendar, expiry string
	err = c.db.QueryRowContext(ctx, `SELECT access_token_enc,COALESCE(refresh_token_enc,''),calendar_id,COALESCE(expiry_at,'') FROM calendar_connections WHERE user_id=? AND provider=? AND COALESCE(account_email,'')=?`, userID, provider, email).Scan(&access, &refresh, &storedCalendar, &expiry)
	if err != nil {
		return nil, "", err
	}
	hc, err := c.buildClient(ctx, userID, access, refresh, storedCalendar, expiry, email)
	return hc, actualCalendar, err
}
