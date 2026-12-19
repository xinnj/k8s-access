ALTER TABLE policies DROP CONSTRAINT policies_profile_check;
ALTER TABLE policies ADD CONSTRAINT policies_profile_check
    CHECK (profile IN ('read', 'write', 'execute', 'log-search', 'skills', 'cluster-admin'));

CREATE TABLE assistant_skills (
    id uuid PRIMARY KEY,
    name text NOT NULL,
    description text NOT NULL,
    enabled boolean NOT NULL DEFAULT true,
    is_global boolean NOT NULL DEFAULT false,
    created_by uuid REFERENCES users (id) ON DELETE SET NULL,
    updated_by uuid REFERENCES users (id) ON DELETE SET NULL,
    created_at timestamptz NOT NULL DEFAULT now(),
    updated_at timestamptz NOT NULL DEFAULT now()
);
CREATE UNIQUE INDEX assistant_skills_name_idx ON assistant_skills (name);

CREATE TABLE assistant_skill_files (
    skill_id uuid NOT NULL REFERENCES assistant_skills (id) ON DELETE CASCADE,
    path text NOT NULL,
    content text NOT NULL,
    size integer NOT NULL CHECK (size >= 0),
    PRIMARY KEY (skill_id, path)
);

CREATE TABLE assistant_skill_clusters (
    skill_id uuid NOT NULL REFERENCES assistant_skills (id) ON DELETE CASCADE,
    cluster_id uuid NOT NULL REFERENCES clusters (id) ON DELETE CASCADE,
    included boolean NOT NULL,
    PRIMARY KEY (skill_id, cluster_id)
);
CREATE INDEX assistant_skill_clusters_cluster_idx
    ON assistant_skill_clusters (cluster_id);
