package store_test

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"os"
	"sort"
	"testing"

	"github.com/golang-migrate/migrate/v4"
	migratepgx "github.com/golang-migrate/migrate/v4/database/pgx/v5"
	"github.com/golang-migrate/migrate/v4/source/iofs"
	"github.com/google/uuid"
	"github.com/xinnj/k8s-access/internal/store"
	"github.com/xinnj/k8s-access/internal/testdb"
)

func skillTestUser(t *testing.T, db *store.DB, email string) *store.User {
	t.Helper()
	user, err := db.CreateUser(context.Background(), store.CreateUserParams{
		Email: email, DisplayName: "Skill Admin",
	})
	if err != nil {
		t.Fatalf("CreateUser: %v", err)
	}
	return user
}

func skillTestCluster(t *testing.T, db *store.DB, name string) *store.Cluster {
	t.Helper()
	cluster, err := db.CreateCluster(context.Background(), store.CreateClusterParams{
		Name: name, AccessMode: store.AccessModeDirect,
	})
	if err != nil {
		t.Fatalf("CreateCluster(%s): %v", name, err)
	}
	return cluster
}

func skillBundleFiles(body string, supporting map[string]string) []store.SkillFile {
	files := []store.SkillFile{{Path: "SKILL.md", Content: body, Size: len(body)}}
	paths := make([]string, 0, len(supporting))
	for path := range supporting {
		paths = append(paths, path)
	}
	sort.Strings(paths)
	for _, path := range paths {
		content := supporting[path]
		files = append(files, store.SkillFile{Path: path, Content: content, Size: len(content)})
	}
	return files
}

func mustCreateSkill(t *testing.T, db *store.DB, userID uuid.UUID, name, body string, supporting map[string]string) *store.Skill {
	t.Helper()
	skill, err := db.CreateSkill(context.Background(), store.CreateSkillParams{
		Name: name, Description: name + " description",
		Files:     skillBundleFiles(body, supporting),
		CreatedBy: userID,
	})
	if err != nil {
		t.Fatalf("CreateSkill(%s): %v", name, err)
	}
	return skill
}

func effectiveNames(skills []store.EffectiveSkill) []string {
	names := make([]string, 0, len(skills))
	for _, skill := range skills {
		names = append(names, skill.Name)
	}
	return names
}

func TestSkillsMigrationUpDown(t *testing.T) {
	db, dsn := testdb.NewUnmigratedWithDSN(t)
	ctx := context.Background()

	sqlDB, err := sql.Open("pgx", dsn)
	if err != nil {
		t.Fatalf("open migration connection: %v", err)
	}
	defer sqlDB.Close()
	driver, err := migratepgx.WithInstance(sqlDB, &migratepgx.Config{})
	if err != nil {
		t.Fatalf("migration driver: %v", err)
	}
	source, err := iofs.New(os.DirFS("migrations"), ".")
	if err != nil {
		t.Fatalf("migration source: %v", err)
	}
	m, err := migrate.NewWithInstance("iofs", source, "pgx5", driver)
	if err != nil {
		t.Fatalf("migrator: %v", err)
	}
	defer func() { _, _ = m.Close() }()

	if err := m.Migrate(20); err != nil {
		t.Fatalf("migrate to 0020: %v", err)
	}
	group, err := db.CreateGroup(ctx, "skills-migration-team")
	if err != nil {
		t.Fatalf("CreateGroup: %v", err)
	}
	cluster := skillTestCluster(t, db, "skills-migration-cluster")
	if _, err := db.PutPolicy(ctx, store.PutPolicyParams{
		GroupID: group.ID, ClusterID: cluster.ID, Profile: store.Profile("skills"),
		Namespaces: []string{"*"},
	}); err == nil {
		t.Fatal("profile skills accepted before migration 0021")
	}

	if err := m.Migrate(21); err != nil {
		t.Fatalf("migrate to 0021: %v", err)
	}
	if _, err := db.PutPolicy(ctx, store.PutPolicyParams{
		GroupID: group.ID, ClusterID: cluster.ID, Profile: store.Profile("skills"),
		Namespaces: []string{"*"},
	}); err != nil {
		t.Fatalf("PutPolicy skills after 0021: %v", err)
	}
	var exists bool
	if err := db.Pool.QueryRow(ctx,
		`SELECT to_regclass('assistant_skills') IS NOT NULL`).Scan(&exists); err != nil {
		t.Fatalf("check table: %v", err)
	}
	if !exists {
		t.Fatal("assistant_skills table is missing after 0021")
	}
	if err := m.Steps(-1); err == nil {
		t.Fatal("down migration succeeded while a skills policy exists")
	}
	if _, err := db.Pool.Exec(ctx,
		`DELETE FROM policies WHERE profile = 'skills'`); err != nil {
		t.Fatalf("delete skills policy: %v", err)
	}
	// The failed down migration rolled back and left the schema dirty at version 20.
	// Clear the dirty flag at 21 so the retry runs the 0021 down again.
	if err := m.Force(21); err != nil {
		t.Fatalf("force version 21: %v", err)
	}
	if err := m.Steps(-1); err != nil {
		t.Fatalf("down migration after deleting skills policies: %v", err)
	}
	if err := db.Pool.QueryRow(ctx,
		`SELECT to_regclass('assistant_skills') IS NOT NULL`).Scan(&exists); err != nil {
		t.Fatalf("check table after down: %v", err)
	}
	if exists {
		t.Fatal("assistant_skills table survived the down migration")
	}
}

func TestCreateListGetAndDeleteSkill(t *testing.T) {
	db := testDB(t)
	ctx := context.Background()
	user := skillTestUser(t, db, "skills-owner@example.com")

	created, err := db.CreateSkill(ctx, store.CreateSkillParams{
		Name: "checkout", Description: "Checkout troubleshooting",
		Files:     skillBundleFiles("# Checkout\nSteps", map[string]string{"references/runbook.md": "runbook"}),
		CreatedBy: user.ID,
	})
	if err != nil {
		t.Fatalf("CreateSkill: %v", err)
	}
	if !created.Enabled || created.IsGlobal {
		t.Fatalf("new skill defaults = enabled %v global %v, want true/false", created.Enabled, created.IsGlobal)
	}
	if len(created.Files) != 2 || created.Files[0].Path != "SKILL.md" || created.Files[1].Path != "references/runbook.md" {
		t.Fatalf("created files = %+v", created.Files)
	}

	listed, err := db.ListSkills(ctx)
	if err != nil {
		t.Fatalf("ListSkills: %v", err)
	}
	if len(listed) != 1 || listed[0].ID != created.ID {
		t.Fatalf("ListSkills = %+v", listed)
	}
	for _, file := range listed[0].Files {
		if file.Content != "" {
			t.Fatalf("ListSkills leaked content for %s", file.Path)
		}
		if file.Size == 0 {
			t.Fatalf("ListSkills size missing for %s", file.Path)
		}
	}
	if len(listed[0].Overrides) != 0 {
		t.Fatalf("overrides = %+v, want none", listed[0].Overrides)
	}

	fetched, err := db.GetSkill(ctx, created.ID)
	if err != nil {
		t.Fatalf("GetSkill: %v", err)
	}
	if len(fetched.Files) != 2 || fetched.Files[0].Content != "# Checkout\nSteps" || fetched.Files[1].Content != "runbook" {
		t.Fatalf("GetSkill files = %+v", fetched.Files)
	}
	if _, err := db.GetSkill(ctx, uuid.New()); !errors.Is(err, store.ErrNotFound) {
		t.Fatalf("GetSkill unknown error = %v, want ErrNotFound", err)
	}

	if err := db.DeleteSkill(ctx, created.ID); err != nil {
		t.Fatalf("DeleteSkill: %v", err)
	}
	var fileCount int
	if err := db.Pool.QueryRow(ctx,
		`SELECT count(*) FROM assistant_skill_files WHERE skill_id = $1`, created.ID).Scan(&fileCount); err != nil {
		t.Fatalf("count files: %v", err)
	}
	if fileCount != 0 {
		t.Fatalf("files after delete = %d, want 0", fileCount)
	}
	if err := db.DeleteSkill(ctx, created.ID); !errors.Is(err, store.ErrNotFound) {
		t.Fatalf("second DeleteSkill = %v, want ErrNotFound", err)
	}
}

func TestSkillNameUnique(t *testing.T) {
	db := testDB(t)
	ctx := context.Background()
	user := skillTestUser(t, db, "unique@example.com")
	cluster := skillTestCluster(t, db, "unique-cluster")

	first := mustCreateSkill(t, db, user.ID, "checkout", "body", nil)
	second := mustCreateSkill(t, db, user.ID, "database", "body", nil)
	if _, err := db.CreateSkill(ctx, store.CreateSkillParams{
		Name: "checkout", Description: "dupe",
		Files: skillBundleFiles("body", nil), CreatedBy: user.ID,
	}); !errors.Is(err, store.ErrSkillNameExists) {
		t.Fatalf("duplicate create error = %v, want ErrSkillNameExists", err)
	}
	if _, err := db.ReplaceSkill(ctx, second.ID, store.ReplaceSkillParams{
		Name: "checkout", Description: "collide",
		Files: skillBundleFiles("body", nil), UpdatedBy: user.ID,
	}); !errors.Is(err, store.ErrSkillNameExists) {
		t.Fatalf("duplicate replace error = %v, want ErrSkillNameExists", err)
	}

	if _, err := db.UpdateSkillSettings(ctx, first.ID, true, true, user.ID); err != nil {
		t.Fatalf("UpdateSkillSettings global: %v", err)
	}
	if err := db.SetClusterSkills(ctx, cluster.ID, map[uuid.UUID]bool{first.ID: false}); err != nil {
		t.Fatalf("SetClusterSkills override: %v", err)
	}
	replaced, err := db.ReplaceSkill(ctx, first.ID, store.ReplaceSkillParams{
		Name: "checkout", Description: "updated",
		Files:     skillBundleFiles("new body", map[string]string{"notes.md": "notes"}),
		UpdatedBy: user.ID,
	})
	if err != nil {
		t.Fatalf("ReplaceSkill same name: %v", err)
	}
	if !replaced.Enabled || !replaced.IsGlobal {
		t.Fatalf("replace reset settings: enabled %v global %v", replaced.Enabled, replaced.IsGlobal)
	}
	if len(replaced.Overrides) != 1 || replaced.Overrides[0].ClusterID != cluster.ID || replaced.Overrides[0].Included {
		t.Fatalf("replace changed overrides: %+v", replaced.Overrides)
	}
	if len(replaced.Files) != 2 || replaced.Files[0].Content != "new body" || replaced.Files[1].Path != "notes.md" {
		t.Fatalf("replace files = %+v", replaced.Files)
	}
	if _, err := db.ReplaceSkill(ctx, uuid.New(), store.ReplaceSkillParams{
		Name: "nope", Description: "x", Files: skillBundleFiles("b", nil), UpdatedBy: user.ID,
	}); !errors.Is(err, store.ErrNotFound) {
		t.Fatalf("replace unknown error = %v, want ErrNotFound", err)
	}
}

func TestSkillEffectiveResolution(t *testing.T) {
	db := testDB(t)
	ctx := context.Background()
	user := skillTestUser(t, db, "resolve@example.com")
	prod := skillTestCluster(t, db, "resolve-prod")
	staging := skillTestCluster(t, db, "resolve-staging")

	a := mustCreateSkill(t, db, user.ID, "alpha", "# Alpha", map[string]string{
		"references/runbook.md": "runbook", "notes.txt": "notes",
	})
	b := mustCreateSkill(t, db, user.ID, "beta", "# Beta", nil)
	c := mustCreateSkill(t, db, user.ID, "gamma", "# Gamma", nil)
	d := mustCreateSkill(t, db, user.ID, "delta", "# Delta", nil)

	if _, err := db.UpdateSkillSettings(ctx, a.ID, true, true, user.ID); err != nil {
		t.Fatalf("alpha global: %v", err)
	}
	if err := db.SetClusterSkills(ctx, staging.ID, map[uuid.UUID]bool{a.ID: false}); err != nil {
		t.Fatalf("override alpha off on staging: %v", err)
	}
	if err := db.SetClusterSkills(ctx, prod.ID, map[uuid.UUID]bool{b.ID: true}); err != nil {
		t.Fatalf("pick beta on prod: %v", err)
	}
	if _, err := db.UpdateSkillSettings(ctx, c.ID, false, true, user.ID); err != nil {
		t.Fatalf("gamma disabled global: %v", err)
	}
	if _, err := db.UpdateSkillSettings(ctx, d.ID, true, true, user.ID); err != nil {
		t.Fatalf("delta global: %v", err)
	}

	prodEffective, err := db.ListEffectiveSkills(ctx, prod.ID)
	if err != nil {
		t.Fatalf("ListEffectiveSkills prod: %v", err)
	}
	if got := effectiveNames(prodEffective); len(got) != 3 || got[0] != "alpha" || got[1] != "beta" || got[2] != "delta" {
		t.Fatalf("prod effective = %v, want [alpha beta delta]", got)
	}
	stagingEffective, err := db.ListEffectiveSkills(ctx, staging.ID)
	if err != nil {
		t.Fatalf("ListEffectiveSkills staging: %v", err)
	}
	if got := effectiveNames(stagingEffective); len(got) != 1 || got[0] != "delta" {
		t.Fatalf("staging effective = %v, want [delta]", got)
	}

	alpha, err := db.GetEffectiveSkill(ctx, prod.ID, "alpha")
	if err != nil {
		t.Fatalf("GetEffectiveSkill alpha: %v", err)
	}
	if alpha.Body != "# Alpha" {
		t.Fatalf("alpha body = %q", alpha.Body)
	}
	if len(alpha.Files) != 2 || alpha.Files[0] != "notes.txt" || alpha.Files[1] != "references/runbook.md" {
		t.Fatalf("alpha supporting files = %v", alpha.Files)
	}
	if _, err := db.GetEffectiveSkill(ctx, staging.ID, "alpha"); !errors.Is(err, store.ErrNotFound) {
		t.Fatalf("alpha on staging error = %v, want ErrNotFound", err)
	}
	if _, err := db.GetEffectiveSkill(ctx, prod.ID, "gamma"); !errors.Is(err, store.ErrNotFound) {
		t.Fatalf("disabled gamma error = %v, want ErrNotFound", err)
	}
	content, err := db.ReadSkillFile(ctx, prod.ID, "alpha", "references/runbook.md")
	if err != nil {
		t.Fatalf("ReadSkillFile: %v", err)
	}
	if content != "runbook" {
		t.Fatalf("runbook content = %q", content)
	}
	if _, err := db.ReadSkillFile(ctx, staging.ID, "alpha", "references/runbook.md"); !errors.Is(err, store.ErrNotFound) {
		t.Fatalf("ReadSkillFile on staging = %v, want ErrNotFound", err)
	}
	if _, err := db.ReadSkillFile(ctx, prod.ID, "alpha", "missing.md"); !errors.Is(err, store.ErrNotFound) {
		t.Fatalf("ReadSkillFile missing = %v, want ErrNotFound", err)
	}
}

func TestSkillSettingsAndGlobalToggleKeepsOverrides(t *testing.T) {
	db := testDB(t)
	ctx := context.Background()
	user := skillTestUser(t, db, "toggle@example.com")
	prod := skillTestCluster(t, db, "toggle-prod")
	staging := skillTestCluster(t, db, "toggle-staging")

	a := mustCreateSkill(t, db, user.ID, "alpha", "# Alpha", nil)
	b := mustCreateSkill(t, db, user.ID, "beta", "# Beta", nil)
	if _, err := db.UpdateSkillSettings(ctx, a.ID, true, true, user.ID); err != nil {
		t.Fatalf("alpha global: %v", err)
	}
	if err := db.SetClusterSkills(ctx, staging.ID, map[uuid.UUID]bool{a.ID: false}); err != nil {
		t.Fatalf("staging override: %v", err)
	}
	if _, err := db.UpdateSkillSettings(ctx, a.ID, false, true, user.ID); err != nil {
		t.Fatalf("disable alpha: %v", err)
	}
	if _, err := db.UpdateSkillSettings(ctx, a.ID, true, true, user.ID); err != nil {
		t.Fatalf("re-enable alpha: %v", err)
	}
	fetched, err := db.GetSkill(ctx, a.ID)
	if err != nil {
		t.Fatalf("GetSkill: %v", err)
	}
	if len(fetched.Overrides) != 1 || fetched.Overrides[0].ClusterID != staging.ID || fetched.Overrides[0].Included {
		t.Fatalf("overrides after toggle = %+v", fetched.Overrides)
	}
	_ = prod

	if err := db.SetClusterSkills(ctx, prod.ID, map[uuid.UUID]bool{b.ID: true}); err != nil {
		t.Fatalf("pick beta on prod: %v", err)
	}
	if _, err := db.UpdateSkillSettings(ctx, b.ID, true, true, user.ID); err != nil {
		t.Fatalf("make beta global: %v", err)
	}
	states, err := db.ListClusterSkills(ctx, prod.ID)
	if err != nil {
		t.Fatalf("ListClusterSkills: %v", err)
	}
	var betaState *store.ClusterSkillState
	for i := range states {
		if states[i].Name == "beta" {
			betaState = &states[i]
		}
	}
	if betaState == nil || !betaState.Effective || !betaState.Overridden || !betaState.IsGlobal {
		t.Fatalf("beta state on prod = %+v, want effective+overridden+global", betaState)
	}
}

func TestSetClusterSkillsReplacesOverrides(t *testing.T) {
	db := testDB(t)
	ctx := context.Background()
	user := skillTestUser(t, db, "clusterpicks@example.com")
	prod := skillTestCluster(t, db, "picks-prod")

	a := mustCreateSkill(t, db, user.ID, "alpha", "# Alpha", nil)
	b := mustCreateSkill(t, db, user.ID, "beta", "# Beta", nil)
	c := mustCreateSkill(t, db, user.ID, "gamma", "# Gamma", nil)
	if _, err := db.UpdateSkillSettings(ctx, a.ID, true, true, user.ID); err != nil {
		t.Fatalf("alpha global: %v", err)
	}
	if err := db.SetClusterSkills(ctx, prod.ID, map[uuid.UUID]bool{a.ID: false, b.ID: true}); err != nil {
		t.Fatalf("SetClusterSkills: %v", err)
	}
	fetchedA, err := db.GetSkill(ctx, a.ID)
	if err != nil {
		t.Fatalf("GetSkill alpha: %v", err)
	}
	if len(fetchedA.Overrides) != 1 || fetchedA.Overrides[0].Included {
		t.Fatalf("alpha overrides = %+v, want one included=false", fetchedA.Overrides)
	}
	fetchedB, err := db.GetSkill(ctx, b.ID)
	if err != nil {
		t.Fatalf("GetSkill beta: %v", err)
	}
	if len(fetchedB.Overrides) != 1 || !fetchedB.Overrides[0].Included {
		t.Fatalf("beta overrides = %+v, want one included=true", fetchedB.Overrides)
	}
	fetchedC, err := db.GetSkill(ctx, c.ID)
	if err != nil {
		t.Fatalf("GetSkill gamma: %v", err)
	}
	if len(fetchedC.Overrides) != 0 {
		t.Fatalf("gamma overrides = %+v, want none", fetchedC.Overrides)
	}

	// A second save choosing each skill's default removes every override row.
	if err := db.SetClusterSkills(ctx, prod.ID, map[uuid.UUID]bool{a.ID: true, b.ID: false, c.ID: false}); err != nil {
		t.Fatalf("SetClusterSkills second: %v", err)
	}
	states, err := db.ListClusterSkills(ctx, prod.ID)
	if err != nil {
		t.Fatalf("ListClusterSkills: %v", err)
	}
	for _, state := range states {
		if state.Overridden {
			t.Fatalf("state %s still overridden after defaults: %+v", state.Name, state)
		}
	}
	if err := db.SetClusterSkills(ctx, prod.ID, map[uuid.UUID]bool{uuid.New(): true}); !errors.Is(err, store.ErrNotFound) {
		t.Fatalf("unknown skill error = %v, want ErrNotFound", err)
	}
	if err := db.SetClusterSkills(ctx, uuid.New(), map[uuid.UUID]bool{}); !errors.Is(err, store.ErrNotFound) {
		t.Fatalf("unknown cluster error = %v, want ErrNotFound", err)
	}
}

func TestSkillEffectiveCap(t *testing.T) {
	db := testDB(t)
	ctx := context.Background()
	user := skillTestUser(t, db, "cap@example.com")
	prod := skillTestCluster(t, db, "cap-prod")

	for i := 0; i < 20; i++ {
		skill := mustCreateSkill(t, db, user.ID, fmt.Sprintf("cap-%02d", i), "body", nil)
		if _, err := db.UpdateSkillSettings(ctx, skill.ID, true, true, user.ID); err != nil {
			t.Fatalf("make %d global: %v", i, err)
		}
	}
	extra := mustCreateSkill(t, db, user.ID, "cap-extra", "body", nil)
	_, err := db.UpdateSkillSettings(ctx, extra.ID, true, true, user.ID)
	var limitErr *store.SkillLimitError
	if !errors.As(err, &limitErr) {
		t.Fatalf("global over cap error = %v, want *SkillLimitError", err)
	}
	if limitErr.ClusterName != "cap-prod" || limitErr.Count != 21 {
		t.Fatalf("limit error = %+v, want cap-prod/21", limitErr)
	}
	limitErr = nil
	if err := db.SetClusterSkills(ctx, prod.ID, map[uuid.UUID]bool{extra.ID: true}); !errors.As(err, &limitErr) {
		t.Fatalf("pick over cap error = %v, want *SkillLimitError", err)
	}
}

func TestSkillCapCountsClusterOverrides(t *testing.T) {
	db := testDB(t)
	ctx := context.Background()
	user := skillTestUser(t, db, "cap-overrides@example.com")
	prod := skillTestCluster(t, db, "cap2-prod")
	staging := skillTestCluster(t, db, "cap2-staging")

	ids := make([]uuid.UUID, 0, 20)
	for i := 0; i < 20; i++ {
		skill := mustCreateSkill(t, db, user.ID, fmt.Sprintf("cap2-%02d", i), "body", nil)
		if _, err := db.UpdateSkillSettings(ctx, skill.ID, true, true, user.ID); err != nil {
			t.Fatalf("make %d global: %v", i, err)
		}
		ids = append(ids, skill.ID)
	}
	// Every cluster turns the first global skill off, so each has 19 effective skills.
	if err := db.SetClusterSkills(ctx, prod.ID, map[uuid.UUID]bool{ids[0]: false}); err != nil {
		t.Fatalf("prod override: %v", err)
	}
	if err := db.SetClusterSkills(ctx, staging.ID, map[uuid.UUID]bool{ids[0]: false}); err != nil {
		t.Fatalf("staging override: %v", err)
	}
	extra := mustCreateSkill(t, db, user.ID, "cap2-extra", "body", nil)
	if _, err := db.UpdateSkillSettings(ctx, extra.ID, true, true, user.ID); err != nil {
		t.Fatalf("global 21st allowed under overrides: %v", err)
	}
	effective, err := db.ListEffectiveSkills(ctx, prod.ID)
	if err != nil {
		t.Fatalf("ListEffectiveSkills: %v", err)
	}
	if got := len(effective); got != 20 {
		t.Fatalf("prod effective count = %d, want 20", got)
	}
}

func TestSetClusterSkillsPreservesOmittedOverrides(t *testing.T) {
	db := testDB(t)
	ctx := context.Background()
	user := skillTestUser(t, db, "partial-choices@example.com")
	prod := skillTestCluster(t, db, "partial-choices-prod")

	disabled := mustCreateSkill(t, db, user.ID, "alpha", "# Alpha", nil)
	other := mustCreateSkill(t, db, user.ID, "beta", "# Beta", nil)
	if _, err := db.UpdateSkillSettings(ctx, disabled.ID, true, true, user.ID); err != nil {
		t.Fatalf("alpha global: %v", err)
	}
	if err := db.SetClusterSkills(ctx, prod.ID, map[uuid.UUID]bool{disabled.ID: false}); err != nil {
		t.Fatalf("override alpha off on prod: %v", err)
	}
	if _, err := db.UpdateSkillSettings(ctx, disabled.ID, false, true, user.ID); err != nil {
		t.Fatalf("disable alpha: %v", err)
	}

	// A Configure skills save sends choices only for enabled skills; the disabled
	// skill's override must survive.
	if err := db.SetClusterSkills(ctx, prod.ID, map[uuid.UUID]bool{other.ID: true}); err != nil {
		t.Fatalf("SetClusterSkills partial: %v", err)
	}
	fetched, err := db.GetSkill(ctx, disabled.ID)
	if err != nil {
		t.Fatalf("GetSkill: %v", err)
	}
	if len(fetched.Overrides) != 1 || fetched.Overrides[0].ClusterID != prod.ID || fetched.Overrides[0].Included {
		t.Fatalf("disabled skill overrides = %+v, want staging-style override preserved", fetched.Overrides)
	}
	// Re-enabling the skill must not make it effective on prod (the override stays off).
	if _, err := db.UpdateSkillSettings(ctx, disabled.ID, true, true, user.ID); err != nil {
		t.Fatalf("re-enable alpha: %v", err)
	}
	effective, err := db.ListEffectiveSkills(ctx, prod.ID)
	if err != nil {
		t.Fatalf("ListEffectiveSkills: %v", err)
	}
	for _, skill := range effective {
		if skill.Name == "alpha" {
			t.Fatalf("alpha became effective on prod after re-enable: %+v", effective)
		}
	}
}
