package example

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/aurimasniekis/go-x/apperr"
	"github.com/aurimasniekis/go-x/humakit"
	"github.com/aurimasniekis/go-x/sqlitedb"
	"github.com/aurimasniekis/go-x/ulid"

	"github.com/aurimasniekis/go-x-small-spa-template/internal/store"
)

// kind names the resource in the audit log, the change feed and events.
const kind = "resource"

// Resource is something the application manages.
type Resource struct {
	ID          string    `json:"id"`
	Name        string    `json:"name"`
	Description string    `json:"description"`
	Tags        []string  `json:"tags"`
	Enabled     bool      `json:"enabled"`
	ReviewAt    time.Time `json:"review_at,omitzero" doc:"When to look at it again, in UTC"`
	CreatedAt   time.Time `json:"created_at"`
	UpdatedAt   time.Time `json:"updated_at"`
	Version     int64     `json:"version"`
	// ETag is the tag to send as If-Match when changing this version.
	humakit.ETagField
}

// VersionOf is the source of the entity tag.
func (r Resource) VersionOf() any { return r.Version }

// Input creates or changes a resource.
type Input struct {
	Name        string   `json:"name" minLength:"1" maxLength:"100" doc:"Unique, whatever the case"`
	Description string   `json:"description" required:"false" maxLength:"2000"`
	Tags        []string `json:"tags" required:"false" maxItems:"20" doc:"Lower-case letters, digits and dashes"`
	Enabled     bool     `json:"enabled"`
	// ReviewAt is an instant: whoever sends it names its offset.
	ReviewAt time.Time `json:"review_at,omitzero" required:"false" doc:"When to look at it again; leave out for none"`
	// keepReview leaves the stored time as it is, for a caller that has no
	// field for it.
	keepReview bool
}

// Service manages resources.
type Service struct{ st *store.Store }

// New returns the service.
func New(st *store.Store) *Service { return &Service{st: st} }

var tagRE = regexp.MustCompile(`^[a-z0-9][a-z0-9-]{0,31}$`)

func (in *Input) validate() error {
	var v apperr.Validation
	in.Name, in.Description = strings.TrimSpace(in.Name), strings.TrimSpace(in.Description)
	v.Check(in.Name != "" && len(in.Name) <= 400, "name", "must be 1 to 100 characters")
	v.Check(len(in.Description) <= 8000, "description", "is too long")
	in.Tags = slices.Clone(in.Tags)
	slices.Sort(in.Tags)
	if in.Tags = slices.Compact(in.Tags); in.Tags == nil {
		in.Tags = []string{}
	}
	v.Check(len(in.Tags) <= 20, "tags", "must be at most 20")
	for _, t := range in.Tags {
		v.Check(tagRE.MatchString(t), "tags", "%q must be lower-case letters, digits and dashes, at most 32", t)
	}
	// An offset can move a four-digit year out of what JSON can write.
	if year := in.ReviewAt.UTC().Year(); !in.ReviewAt.IsZero() {
		v.Check(year >= 1 && year <= 9999, "review_at", "must be between the years 1 and 9999 in UTC")
	}
	return v.Err()
}

// stored is a time as the database has it: NULL when there is none.
func stored(t time.Time) sql.NullInt64 {
	return sql.NullInt64{Int64: t.UnixMilli(), Valid: !t.IsZero()}
}

const columns = `id, name, description, tags, enabled, review_at, created_at, updated_at, version`

func scan(row func(...any) error) (Resource, error) {
	var r Resource
	var tags string
	var created, updated int64
	var review sql.NullInt64
	if err := row(&r.ID, &r.Name, &r.Description, &tags, &r.Enabled, &review, &created, &updated, &r.Version); err != nil {
		return r, err
	}
	if review.Valid {
		r.ReviewAt = sqlitedb.FromMillis(review.Int64)
	}
	r.CreatedAt, r.UpdatedAt = sqlitedb.FromMillis(created), sqlitedb.FromMillis(updated)
	r.SetETag(humakit.ETag(r.VersionOf()))
	return r, json.Unmarshal([]byte(tags), &r.Tags)
}

type querier interface {
	QueryRowContext(ctx context.Context, query string, args ...any) *sql.Row
}

func get(ctx context.Context, q querier, id string) (Resource, error) {
	r, err := scan(q.QueryRowContext(ctx, `SELECT `+columns+` FROM resources WHERE id = ?`, id).Scan)
	if errors.Is(err, sql.ErrNoRows) {
		return r, apperr.New(apperr.CodeNotFound, "no such resource")
	}
	return r, err
}

// Get returns one resource.
func (s *Service) Get(ctx context.Context, id string) (Resource, error) {
	return get(ctx, s.st.Read(), id)
}

// Query selects a page of resources.
type Query struct {
	// Search is text the name or description must contain.
	Search string
	Tag    string
	// Enabled is "true", "false" or "" for both.
	Enabled string
	// Sort is a field of sorts, with a dash in front for descending.
	Sort string
}

// sorts maps what the API sorts by to a column.
//
//nolint:gochecknoglobals // read-only table
var sorts = map[string]string{"name": "name COLLATE NOCASE", "created_at": "created_at", "updated_at": "updated_at"}

//nolint:gochecknoglobals // read-only
var likeEscaper = strings.NewReplacer(`\`, `\\`, `%`, `\%`, `_`, `\_`)

// List returns a page of resources. The cursor holds the last one's position
// in the order, so rows added meanwhile neither repeat nor hide others.
func (s *Service) List(ctx context.Context, q Query, page humakit.PageParams) (humakit.Page[Resource], error) {
	none := humakit.Page[Resource]{Items: []Resource{}}
	field, desc := strings.CutPrefix(q.Sort, "-")
	column, ok := sorts[field]
	if !ok {
		return none, apperr.New(apperr.CodeInvalid, "cannot sort by %q", q.Sort)
	}
	order, compare := " ASC", " > "
	if desc {
		order, compare = " DESC", " < "
	}
	where, args := []string{"1 = 1"}, []any{}
	add := func(cond string, a ...any) { where, args = append(where, cond), append(args, a...) }
	if q.Search != "" {
		like := "%" + likeEscaper.Replace(q.Search) + "%"
		add(`(name LIKE ? ESCAPE '\' OR description LIKE ? ESCAPE '\')`, like, like)
	}
	if q.Tag != "" {
		add(`EXISTS (SELECT 1 FROM json_each(tags) WHERE value = ?)`, q.Tag)
	}
	if q.Enabled != "" {
		add(`enabled = ?`, q.Enabled == "true")
	}
	key, id, err := page.After()
	if err != nil {
		return none, err
	}
	if key != "" {
		sort, value, _ := strings.Cut(key, ":")
		var after any = value
		if field != "name" {
			after, err = strconv.ParseInt(value, 10, 64)
		}
		if sort != q.Sort || err != nil {
			return none, apperr.New(apperr.CodeInvalid, "the cursor is not one of this list")
		}
		add(`(`+column+`, id)`+compare+`(?, ?)`, after, id)
	}
	size := page.Size()
	rows, err := s.st.Read().QueryContext(ctx, `SELECT `+columns+` FROM resources WHERE `+strings.Join(where, " AND ")+
		` ORDER BY `+column+order+`, id`+order+` LIMIT ?`, append(args, size+1)...)
	items, err := store.Collect(rows, err, func(r *sql.Rows) (Resource, error) { return scan(r.Scan) })
	if err != nil {
		return none, err
	}
	return humakit.Paginate(items, size, func(r Resource) (string, string) {
		value := r.Name
		switch field {
		case "created_at":
			value = strconv.FormatInt(r.CreatedAt.UnixMilli(), 10)
		case "updated_at":
			value = strconv.FormatInt(r.UpdatedAt.UnixMilli(), 10)
		}
		return q.Sort + ":" + value, r.ID
	}), nil
}

// record audits a change, tells watching browsers and publishes the event,
// all in the transaction of the change.
func (s *Service) record(ctx context.Context, tx *sqlitedb.Tx, action string, r Resource) error {
	return s.st.Record(ctx, tx, store.Change{Kind: kind, Action: action, ID: r.ID, Name: r.Name, Version: r.Version,
		Details: map[string]any{"tags": r.Tags, "enabled": r.Enabled}, Event: r})
}

func taken(err error, name string) error {
	if sqlitedb.IsConstraint(err) {
		return apperr.New(apperr.CodeAlreadyExists, "a resource named %q exists", name)
	}
	return err
}

// Create adds a resource.
func (s *Service) Create(ctx context.Context, in Input) (r Resource, err error) {
	if err := in.validate(); err != nil {
		return r, err
	}
	id, err := ulid.NewPrefixed("res")
	if err != nil {
		return r, err
	}
	tags, err := json.Marshal(in.Tags)
	if err != nil {
		return r, err
	}
	err = s.st.Tx(ctx, "resource.create", func(tx *sqlitedb.Tx) error {
		if _, err := tx.ExecContext(ctx, `INSERT INTO resources (id, name, description, tags, enabled, review_at, created_at, updated_at) VALUES (?, ?, ?, ?, ?, ?, ?, ?)`,
			id, in.Name, in.Description, string(tags), in.Enabled, stored(in.ReviewAt), tx.NowMillis(), tx.NowMillis()); err != nil {
			return taken(err, in.Name)
		}
		if r, err = get(ctx, tx, id); err != nil {
			return err
		}
		return s.record(ctx, tx, "create", r)
	})
	return r, err
}

// Update replaces a resource that check, which may be nil, accepts.
func (s *Service) Update(ctx context.Context, id string, in Input, check func(Resource) error) (r Resource, err error) {
	if err := in.validate(); err != nil {
		return r, err
	}
	tags, err := json.Marshal(in.Tags)
	if err != nil {
		return r, err
	}
	err = s.st.Tx(ctx, "resource.update", func(tx *sqlitedb.Tx) error {
		cur, err := get(ctx, tx, id)
		if err != nil {
			return err
		}
		if check != nil {
			if err := check(cur); err != nil {
				return err
			}
		}
		if in.keepReview {
			in.ReviewAt = cur.ReviewAt
		}
		if _, err := tx.ExecContext(ctx, `UPDATE resources SET name = ?, description = ?, tags = ?, enabled = ?, review_at = ?, updated_at = ?, version = version + 1 WHERE id = ?`,
			in.Name, in.Description, string(tags), in.Enabled, stored(in.ReviewAt), tx.NowMillis(), id); err != nil {
			return taken(err, in.Name)
		}
		if r, err = get(ctx, tx, id); err != nil {
			return err
		}
		return s.record(ctx, tx, "update", r)
	})
	return r, err
}

// Delete removes a resource.
func (s *Service) Delete(ctx context.Context, id string) error {
	return s.st.Tx(ctx, "resource.delete", func(tx *sqlitedb.Tx) error {
		r, err := get(ctx, tx, id)
		if err != nil {
			return err
		}
		if _, err := tx.ExecContext(ctx, `DELETE FROM resources WHERE id = ?`, id); err != nil {
			return err
		}
		return s.record(ctx, tx, "delete", r)
	})
}
