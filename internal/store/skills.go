package store

import (
	"context"
	"errors"
	"fmt"
	"sort"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
)

// MaxEffectiveSkillsPerCluster caps how many skills a single cluster can offer.
const MaxEffectiveSkillsPerCluster = 20

// ErrSkillNameExists is returned when a skill create or replace reuses a name.
var ErrSkillNameExists = errors.New("skill name already exists")

// SkillLimitError reports that a change would make a cluster exceed the effective cap.
type SkillLimitError struct {
	ClusterName string
	Count       int
}

func (e *SkillLimitError) Error() string {
	return fmt.Sprintf("%s would have %d effective skills; the maximum is %d",
		e.ClusterName, e.Count, MaxEffectiveSkillsPerCluster)
}

// SkillFile is one stored file of a skill bundle.
type SkillFile struct {
	Path    string
	Content string
	Size    int
}

// SkillClusterRef is one per-cluster override row of a skill.
type SkillClusterRef struct {
	ClusterID   uuid.UUID
	ClusterName string
	Included    bool
}

// Skill is an administrator-written troubleshooting guide.
type Skill struct {
	ID          uuid.UUID
	Name        string
	Description string
	Enabled     bool
	IsGlobal    bool
	Files       []SkillFile
	Overrides   []SkillClusterRef
	CreatedAt   time.Time
	UpdatedAt   time.Time
}

// CreateSkillParams describes a skill to insert.
type CreateSkillParams struct {
	Name        string
	Description string
	Files       []SkillFile
	CreatedBy   uuid.UUID
}

// ReplaceSkillParams describes a bundle replacement. Settings and overrides stay.
type ReplaceSkillParams struct {
	Name        string
	Description string
	Files       []SkillFile
	UpdatedBy   uuid.UUID
}

// ClusterSkillState is one skill's availability on a cluster.
type ClusterSkillState struct {
	ID          uuid.UUID
	Name        string
	Description string
	Enabled     bool
	IsGlobal    bool
	Effective   bool
	Overridden  bool
}

// EffectiveSkill is a skill offered on a cluster, with its body and supporting paths.
type EffectiveSkill struct {
	ID          uuid.UUID
	Name        string
	Description string
	Body        string
	Files       []string
}

func isUniqueViolation(err error) bool {
	var pgErr *pgconn.PgError
	return errors.As(err, &pgErr) && pgErr.Code == "23505"
}

func insertSkillFiles(ctx context.Context, tx pgx.Tx, skillID uuid.UUID, files []SkillFile) error {
	for _, file := range files {
		if _, err := tx.Exec(ctx, `
			INSERT INTO assistant_skill_files (skill_id, path, content, size)
			VALUES ($1, $2, $3, $4)`,
			skillID, file.Path, file.Content, len(file.Content)); err != nil {
			return err
		}
	}
	return nil
}

func scanSkill(row pgx.Row) (*Skill, error) {
	var skill Skill
	if err := row.Scan(&skill.ID, &skill.Name, &skill.Description,
		&skill.Enabled, &skill.IsGlobal, &skill.CreatedAt, &skill.UpdatedAt); err != nil {
		return nil, err
	}
	return &skill, nil
}

// ListSkills returns every skill with file metadata (no contents) and overrides.
func (db *DB) ListSkills(ctx context.Context) ([]Skill, error) {
	rows, err := db.Pool.Query(ctx, `
		SELECT id, name, description, enabled, is_global, created_at, updated_at
		FROM assistant_skills ORDER BY name`)
	if err != nil {
		return nil, fmt.Errorf("list skills: %w", err)
	}
	defer rows.Close()
	var skills []Skill
	index := make(map[uuid.UUID]int)
	for rows.Next() {
		skill, err := scanSkill(rows)
		if err != nil {
			return nil, fmt.Errorf("scan skill: %w", err)
		}
		index[skill.ID] = len(skills)
		skill.Files = []SkillFile{}
		skill.Overrides = []SkillClusterRef{}
		skills = append(skills, *skill)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	if len(skills) == 0 {
		return skills, nil
	}

	fileRows, err := db.Pool.Query(ctx, `
		SELECT skill_id, path, size FROM assistant_skill_files
		ORDER BY skill_id, (path = 'SKILL.md') DESC, path`)
	if err != nil {
		return nil, fmt.Errorf("list skill files: %w", err)
	}
	defer fileRows.Close()
	for fileRows.Next() {
		var skillID uuid.UUID
		var file SkillFile
		if err := fileRows.Scan(&skillID, &file.Path, &file.Size); err != nil {
			return nil, fmt.Errorf("scan skill file: %w", err)
		}
		if i, ok := index[skillID]; ok {
			skills[i].Files = append(skills[i].Files, file)
		}
	}
	if err := fileRows.Err(); err != nil {
		return nil, err
	}

	overrideRows, err := db.Pool.Query(ctx, `
		SELECT o.skill_id, o.cluster_id, c.name, o.included
		FROM assistant_skill_clusters o JOIN clusters c ON c.id = o.cluster_id
		ORDER BY o.skill_id, c.name`)
	if err != nil {
		return nil, fmt.Errorf("list skill overrides: %w", err)
	}
	defer overrideRows.Close()
	for overrideRows.Next() {
		var skillID uuid.UUID
		var ref SkillClusterRef
		if err := overrideRows.Scan(&skillID, &ref.ClusterID, &ref.ClusterName, &ref.Included); err != nil {
			return nil, fmt.Errorf("scan skill override: %w", err)
		}
		if i, ok := index[skillID]; ok {
			skills[i].Overrides = append(skills[i].Overrides, ref)
		}
	}
	if err := overrideRows.Err(); err != nil {
		return nil, err
	}
	return skills, nil
}

// GetSkill returns one skill with its file contents and overrides.
func (db *DB) GetSkill(ctx context.Context, id uuid.UUID) (*Skill, error) {
	skill, err := scanSkill(db.Pool.QueryRow(ctx, `
		SELECT id, name, description, enabled, is_global, created_at, updated_at
		FROM assistant_skills WHERE id = $1`, id))
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return nil, ErrNotFound
		}
		return nil, fmt.Errorf("get skill: %w", err)
	}
	rows, err := db.Pool.Query(ctx, `
		SELECT path, content, size FROM assistant_skill_files
		WHERE skill_id = $1 ORDER BY (path = 'SKILL.md') DESC, path`, id)
	if err != nil {
		return nil, fmt.Errorf("get skill files: %w", err)
	}
	defer rows.Close()
	for rows.Next() {
		var file SkillFile
		if err := rows.Scan(&file.Path, &file.Content, &file.Size); err != nil {
			return nil, fmt.Errorf("scan skill file: %w", err)
		}
		skill.Files = append(skill.Files, file)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	overrideRows, err := db.Pool.Query(ctx, `
		SELECT o.cluster_id, c.name, o.included
		FROM assistant_skill_clusters o JOIN clusters c ON c.id = o.cluster_id
		WHERE o.skill_id = $1 ORDER BY c.name`, id)
	if err != nil {
		return nil, fmt.Errorf("get skill overrides: %w", err)
	}
	defer overrideRows.Close()
	for overrideRows.Next() {
		var ref SkillClusterRef
		if err := overrideRows.Scan(&ref.ClusterID, &ref.ClusterName, &ref.Included); err != nil {
			return nil, fmt.Errorf("scan skill override: %w", err)
		}
		skill.Overrides = append(skill.Overrides, ref)
	}
	return skill, overrideRows.Err()
}

// CreateSkill inserts a skill and its files. New skills start enabled and not global.
func (db *DB) CreateSkill(ctx context.Context, params CreateSkillParams) (*Skill, error) {
	tx, err := db.Pool.Begin(ctx)
	if err != nil {
		return nil, fmt.Errorf("begin: %w", err)
	}
	defer func() { _ = tx.Rollback(ctx) }()

	id := uuid.New()
	if _, err := tx.Exec(ctx, `
		INSERT INTO assistant_skills (id, name, description, created_by, updated_by)
		VALUES ($1, $2, $3, $4, $4)`,
		id, params.Name, params.Description, params.CreatedBy); err != nil {
		if isUniqueViolation(err) {
			return nil, ErrSkillNameExists
		}
		return nil, fmt.Errorf("insert skill: %w", err)
	}
	if err := insertSkillFiles(ctx, tx, id, params.Files); err != nil {
		return nil, fmt.Errorf("insert skill files: %w", err)
	}
	if err := tx.Commit(ctx); err != nil {
		return nil, err
	}
	return db.GetSkill(ctx, id)
}

// ReplaceSkill replaces a skill's name, description and files. Settings and overrides stay.
func (db *DB) ReplaceSkill(ctx context.Context, id uuid.UUID, params ReplaceSkillParams) (*Skill, error) {
	tx, err := db.Pool.Begin(ctx)
	if err != nil {
		return nil, fmt.Errorf("begin: %w", err)
	}
	defer func() { _ = tx.Rollback(ctx) }()

	tag, err := tx.Exec(ctx, `
		UPDATE assistant_skills
		SET name = $2, description = $3, updated_by = $4, updated_at = now()
		WHERE id = $1`, id, params.Name, params.Description, params.UpdatedBy)
	if err != nil {
		if isUniqueViolation(err) {
			return nil, ErrSkillNameExists
		}
		return nil, fmt.Errorf("update skill: %w", err)
	}
	if tag.RowsAffected() == 0 {
		return nil, ErrNotFound
	}
	if _, err := tx.Exec(ctx, `DELETE FROM assistant_skill_files WHERE skill_id = $1`, id); err != nil {
		return nil, fmt.Errorf("delete skill files: %w", err)
	}
	if err := insertSkillFiles(ctx, tx, id, params.Files); err != nil {
		return nil, fmt.Errorf("insert skill files: %w", err)
	}
	if err := tx.Commit(ctx); err != nil {
		return nil, err
	}
	return db.GetSkill(ctx, id)
}

// UpdateSkillSettings changes Enabled and Global when no cluster would exceed the cap.
func (db *DB) UpdateSkillSettings(ctx context.Context, id uuid.UUID, enabled, global bool, updatedBy uuid.UUID) (*Skill, error) {
	tx, err := db.Pool.Begin(ctx)
	if err != nil {
		return nil, fmt.Errorf("begin: %w", err)
	}
	defer func() { _ = tx.Rollback(ctx) }()

	var locked int
	if err := tx.QueryRow(ctx, `
		SELECT 1 FROM assistant_skills WHERE id = $1 FOR UPDATE`, id).Scan(&locked); err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return nil, ErrNotFound
		}
		return nil, fmt.Errorf("load skill: %w", err)
	}

	type proposedSkill struct {
		id       uuid.UUID
		name     string
		enabled  bool
		isGlobal bool
	}
	var skills []proposedSkill
	rows, err := tx.Query(ctx, `SELECT id, name, enabled, is_global FROM assistant_skills`)
	if err != nil {
		return nil, fmt.Errorf("load skills: %w", err)
	}
	for rows.Next() {
		var s proposedSkill
		if err := rows.Scan(&s.id, &s.name, &s.enabled, &s.isGlobal); err != nil {
			rows.Close()
			return nil, err
		}
		if s.id == id {
			s.enabled = enabled
			s.isGlobal = global
		}
		skills = append(skills, s)
	}
	if err := rows.Err(); err != nil {
		rows.Close()
		return nil, err
	}
	rows.Close()

	type clusterInfo struct {
		id   uuid.UUID
		name string
	}
	var clusters []clusterInfo
	clusterRows, err := tx.Query(ctx, `SELECT id, name FROM clusters ORDER BY name`)
	if err != nil {
		return nil, fmt.Errorf("load clusters: %w", err)
	}
	for clusterRows.Next() {
		var c clusterInfo
		if err := clusterRows.Scan(&c.id, &c.name); err != nil {
			clusterRows.Close()
			return nil, err
		}
		clusters = append(clusters, c)
	}
	if err := clusterRows.Err(); err != nil {
		clusterRows.Close()
		return nil, err
	}
	clusterRows.Close()

	overrideRows, err := tx.Query(ctx, `SELECT skill_id, cluster_id, included FROM assistant_skill_clusters`)
	if err != nil {
		return nil, fmt.Errorf("load overrides: %w", err)
	}
	overrides := map[uuid.UUID]map[uuid.UUID]bool{}
	for overrideRows.Next() {
		var skillID, clusterID uuid.UUID
		var included bool
		if err := overrideRows.Scan(&skillID, &clusterID, &included); err != nil {
			overrideRows.Close()
			return nil, err
		}
		if overrides[clusterID] == nil {
			overrides[clusterID] = map[uuid.UUID]bool{}
		}
		overrides[clusterID][skillID] = included
	}
	if err := overrideRows.Err(); err != nil {
		overrideRows.Close()
		return nil, err
	}
	overrideRows.Close()

	for _, cluster := range clusters {
		count := 0
		for _, skill := range skills {
			if !skill.enabled {
				continue
			}
			effective := skill.isGlobal
			if included, ok := overrides[cluster.id][skill.id]; ok {
				effective = included
			}
			if effective {
				count++
			}
		}
		if count > MaxEffectiveSkillsPerCluster {
			return nil, &SkillLimitError{ClusterName: cluster.name, Count: count}
		}
	}

	if _, err := tx.Exec(ctx, `
		UPDATE assistant_skills
		SET enabled = $2, is_global = $3, updated_by = $4, updated_at = now()
		WHERE id = $1`, id, enabled, global, updatedBy); err != nil {
		return nil, fmt.Errorf("update skill settings: %w", err)
	}
	if err := tx.Commit(ctx); err != nil {
		return nil, err
	}
	return db.GetSkill(ctx, id)
}

// DeleteSkill removes a skill, its files and its overrides.
func (db *DB) DeleteSkill(ctx context.Context, id uuid.UUID) error {
	tag, err := db.Pool.Exec(ctx, `DELETE FROM assistant_skills WHERE id = $1`, id)
	if err != nil {
		return fmt.Errorf("delete skill: %w", err)
	}
	if tag.RowsAffected() == 0 {
		return ErrNotFound
	}
	return nil
}

// ListClusterSkills returns every skill with its effective and override state for a cluster.
func (db *DB) ListClusterSkills(ctx context.Context, clusterID uuid.UUID) ([]ClusterSkillState, error) {
	rows, err := db.Pool.Query(ctx, `
		SELECT s.id, s.name, s.description, s.enabled, s.is_global,
		       s.enabled AND COALESCE(o.included, s.is_global) AS effective,
		       o.skill_id IS NOT NULL AS overridden
		FROM assistant_skills s
		LEFT JOIN assistant_skill_clusters o
		  ON o.skill_id = s.id AND o.cluster_id = $1
		ORDER BY s.name`, clusterID)
	if err != nil {
		return nil, fmt.Errorf("list cluster skills: %w", err)
	}
	defer rows.Close()
	var states []ClusterSkillState
	for rows.Next() {
		var state ClusterSkillState
		if err := rows.Scan(&state.ID, &state.Name, &state.Description,
			&state.Enabled, &state.IsGlobal, &state.Effective, &state.Overridden); err != nil {
			return nil, fmt.Errorf("scan cluster skill: %w", err)
		}
		states = append(states, state)
	}
	return states, rows.Err()
}

// SetClusterSkills applies a cluster's choices. choices maps skill id to the final
// on/off choice for the skills in the request; a choice equal to the skill's global
// default clears its override, and skills omitted from choices keep their existing
// override (the Configure skills modal sends enabled skills only).
func (db *DB) SetClusterSkills(ctx context.Context, clusterID uuid.UUID, choices map[uuid.UUID]bool) error {
	tx, err := db.Pool.Begin(ctx)
	if err != nil {
		return fmt.Errorf("begin: %w", err)
	}
	defer func() { _ = tx.Rollback(ctx) }()

	var clusterName string
	if err := tx.QueryRow(ctx, `SELECT name FROM clusters WHERE id = $1`, clusterID).Scan(&clusterName); err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return ErrNotFound
		}
		return fmt.Errorf("load cluster: %w", err)
	}
	isGlobal := map[uuid.UUID]bool{}
	rows, err := tx.Query(ctx, `SELECT id, is_global FROM assistant_skills`)
	if err != nil {
		return fmt.Errorf("load skills: %w", err)
	}
	for rows.Next() {
		var id uuid.UUID
		var global bool
		if err := rows.Scan(&id, &global); err != nil {
			rows.Close()
			return fmt.Errorf("scan skill: %w", err)
		}
		isGlobal[id] = global
	}
	if err := rows.Err(); err != nil {
		rows.Close()
		return err
	}
	rows.Close()

	for id := range choices {
		if _, ok := isGlobal[id]; !ok {
			return ErrNotFound
		}
	}
	ids := make([]uuid.UUID, 0, len(choices))
	for id := range choices {
		ids = append(ids, id)
	}
	sort.Slice(ids, func(i, j int) bool { return ids[i].String() < ids[j].String() })
	for _, id := range ids {
		choice := choices[id]
		if choice == isGlobal[id] {
			if _, err := tx.Exec(ctx, `
				DELETE FROM assistant_skill_clusters
				WHERE skill_id = $1 AND cluster_id = $2`, id, clusterID); err != nil {
				return fmt.Errorf("clear cluster skill override: %w", err)
			}
			continue
		}
		if _, err := tx.Exec(ctx, `
			INSERT INTO assistant_skill_clusters (skill_id, cluster_id, included)
			VALUES ($1, $2, $3)
			ON CONFLICT (skill_id, cluster_id) DO UPDATE SET included = EXCLUDED.included`,
			id, clusterID, choice); err != nil {
			return fmt.Errorf("insert cluster skill: %w", err)
		}
	}
	var count int
	if err := tx.QueryRow(ctx, `
		SELECT count(*) FROM assistant_skills s
		LEFT JOIN assistant_skill_clusters o
		  ON o.skill_id = s.id AND o.cluster_id = $1
		WHERE s.enabled AND COALESCE(o.included, s.is_global)`, clusterID).Scan(&count); err != nil {
		return fmt.Errorf("count effective skills: %w", err)
	}
	if count > MaxEffectiveSkillsPerCluster {
		return &SkillLimitError{ClusterName: clusterName, Count: count}
	}
	return tx.Commit(ctx)
}

func loadEffectiveSkills(ctx context.Context, db *DB, clusterID uuid.UUID, nameFilter string) ([]EffectiveSkill, error) {
	rows, err := db.Pool.Query(ctx, `
		SELECT s.id, s.name, s.description
		FROM assistant_skills s
		LEFT JOIN assistant_skill_clusters o
		  ON o.skill_id = s.id AND o.cluster_id = $1
		WHERE s.enabled AND COALESCE(o.included, s.is_global)
		  AND ($2 = '' OR s.name = $2)
		ORDER BY s.name`, clusterID, nameFilter)
	if err != nil {
		return nil, fmt.Errorf("list effective skills: %w", err)
	}
	defer rows.Close()
	var skills []EffectiveSkill
	index := map[uuid.UUID]int{}
	for rows.Next() {
		var skill EffectiveSkill
		if err := rows.Scan(&skill.ID, &skill.Name, &skill.Description); err != nil {
			return nil, fmt.Errorf("scan effective skill: %w", err)
		}
		index[skill.ID] = len(skills)
		skills = append(skills, skill)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	if len(skills) == 0 {
		return skills, nil
	}
	fileRows, err := db.Pool.Query(ctx, `
		SELECT f.skill_id, f.path,
		       CASE WHEN f.path = 'SKILL.md' THEN f.content ELSE '' END
		FROM assistant_skill_files f
		JOIN assistant_skills s ON s.id = f.skill_id
		LEFT JOIN assistant_skill_clusters o
		  ON o.skill_id = s.id AND o.cluster_id = $1
		WHERE s.enabled AND COALESCE(o.included, s.is_global)
		  AND ($2 = '' OR s.name = $2)
		ORDER BY f.skill_id, f.path`, clusterID, nameFilter)
	if err != nil {
		return nil, fmt.Errorf("load effective skill files: %w", err)
	}
	defer fileRows.Close()
	for fileRows.Next() {
		var skillID uuid.UUID
		var path, content string
		if err := fileRows.Scan(&skillID, &path, &content); err != nil {
			return nil, fmt.Errorf("scan effective skill file: %w", err)
		}
		i, ok := index[skillID]
		if !ok {
			continue
		}
		if path == "SKILL.md" {
			skills[i].Body = content
		} else {
			skills[i].Files = append(skills[i].Files, path)
		}
	}
	if err := fileRows.Err(); err != nil {
		return nil, err
	}
	for i := range skills {
		sort.Strings(skills[i].Files)
	}
	return skills, nil
}

// ListEffectiveSkills returns the enabled, global-or-picked skills of a cluster.
func (db *DB) ListEffectiveSkills(ctx context.Context, clusterID uuid.UUID) ([]EffectiveSkill, error) {
	return loadEffectiveSkills(ctx, db, clusterID, "")
}

// GetEffectiveSkill returns one effective skill with its body and supporting paths.
func (db *DB) GetEffectiveSkill(ctx context.Context, clusterID uuid.UUID, name string) (*EffectiveSkill, error) {
	skills, err := loadEffectiveSkills(ctx, db, clusterID, name)
	if err != nil {
		return nil, err
	}
	if len(skills) == 0 {
		return nil, ErrNotFound
	}
	return &skills[0], nil
}

// ReadSkillFile returns one supporting file's content for an effective skill.
func (db *DB) ReadSkillFile(ctx context.Context, clusterID uuid.UUID, skillName, file string) (string, error) {
	var content string
	err := db.Pool.QueryRow(ctx, `
		SELECT f.content
		FROM assistant_skills s
		JOIN assistant_skill_files f ON f.skill_id = s.id AND f.path = $3
		LEFT JOIN assistant_skill_clusters o
		  ON o.skill_id = s.id AND o.cluster_id = $1
		WHERE s.enabled AND COALESCE(o.included, s.is_global) AND s.name = $2`,
		clusterID, skillName, file).Scan(&content)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return "", ErrNotFound
		}
		return "", fmt.Errorf("read skill file: %w", err)
	}
	return content, nil
}
