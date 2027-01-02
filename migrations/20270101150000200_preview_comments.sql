-- filename: 20270101150000200_preview_comments.sql
-- migration-compat: expand

-- ADR-20270101170000: reviewers write notes on the pages of a pull request's
-- preview.

-- +goose Up
SET LOCAL lock_timeout = '5s';

-- A link that lets one reviewer, or everyone it is shared with, comment on one
-- release of a preview. app_id is the production app, preview_app_id the app
-- of the release. An external link asks each reviewer for a name.
CREATE TABLE IF NOT EXISTS preview_comment_links (
    id uuid PRIMARY KEY DEFAULT gen_random_uuid(),
    app_id uuid NOT NULL REFERENCES apps(id) ON DELETE CASCADE,
    account_id uuid NOT NULL REFERENCES accounts(id) ON DELETE CASCADE,
    preview_app_id uuid NOT NULL REFERENCES apps(id) ON DELETE CASCADE,
    deployment_id uuid NOT NULL REFERENCES deployments(id) ON DELETE CASCADE,
    pr_number integer NOT NULL,
    token_digest text NOT NULL,
    external boolean NOT NULL,
    -- The member the link is for; empty on an external link.
    author text NOT NULL DEFAULT '',
    created_by text NOT NULL,
    -- The link ends when this account may no longer use the app.
    created_by_account_id uuid NOT NULL,
    created_at timestamp with time zone NOT NULL,
    expires_at timestamp with time zone NOT NULL,
    CONSTRAINT preview_comment_links_token_digest_key UNIQUE (token_digest),
    CONSTRAINT preview_comment_links_pr_check CHECK (pr_number > 0),
    CONSTRAINT preview_comment_links_digest_check CHECK (length(token_digest) = 64),
    CONSTRAINT preview_comment_links_author_check CHECK (external = (author = '') AND length(author) <= 320 AND length(created_by) BETWEEN 1 AND 320)
);
CREATE INDEX IF NOT EXISTS preview_comment_links_app_idx ON preview_comment_links (app_id, pr_number);
CREATE INDEX IF NOT EXISTS preview_comment_links_account_idx ON preview_comment_links (account_id);
CREATE INDEX IF NOT EXISTS preview_comment_links_preview_app_idx ON preview_comment_links (preview_app_id);
CREATE INDEX IF NOT EXISTS preview_comment_links_deployment_idx ON preview_comment_links (deployment_id);
CREATE INDEX IF NOT EXISTS preview_comment_links_expires_idx ON preview_comment_links (expires_at);

-- One note on one place of a page. x and y are the place inside the element,
-- in hundredths of a percent. github_due says the pull request does not show
-- the note as it is now.
CREATE TABLE IF NOT EXISTS preview_comments (
    id uuid PRIMARY KEY DEFAULT gen_random_uuid(),
    app_id uuid NOT NULL REFERENCES apps(id) ON DELETE CASCADE,
    account_id uuid NOT NULL REFERENCES accounts(id) ON DELETE CASCADE,
    deployment_id uuid REFERENCES deployments(id) ON DELETE SET NULL,
    link_id uuid REFERENCES preview_comment_links(id) ON DELETE SET NULL,
    pr_number integer NOT NULL,
    commit_sha text NOT NULL DEFAULT '',
    page text NOT NULL,
    selector text NOT NULL DEFAULT '',
    element_text text NOT NULL DEFAULT '',
    x integer NOT NULL,
    y integer NOT NULL,
    viewport_width integer NOT NULL,
    body text NOT NULL,
    author text NOT NULL,
    external boolean NOT NULL,
    state text NOT NULL DEFAULT 'open',
    resolved_by text NOT NULL DEFAULT '',
    resolved_at timestamp with time zone,
    github_due boolean NOT NULL DEFAULT true,
    github_url text NOT NULL DEFAULT '',
    attempts bigint NOT NULL DEFAULT 0,
    next_attempt_at timestamp with time zone NOT NULL,
    created_at timestamp with time zone NOT NULL,
    -- When the note was written, resolved or opened again.
    changed_at timestamp with time zone NOT NULL,
    CONSTRAINT preview_comments_state_check CHECK (state IN ('open', 'resolved')),
    CONSTRAINT preview_comments_resolved_check CHECK ((state = 'resolved') = (resolved_at IS NOT NULL)),
    CONSTRAINT preview_comments_place_check CHECK (x BETWEEN 0 AND 10000 AND y BETWEEN 0 AND 10000 AND viewport_width BETWEEN 1 AND 20000),
    CONSTRAINT preview_comments_pr_check CHECK (pr_number > 0),
    CONSTRAINT preview_comments_text_check CHECK (length(body) BETWEEN 1 AND 4000 AND length(page) BETWEEN 1 AND 2000 AND length(selector) <= 1000
        AND length(element_text) <= 400 AND length(author) BETWEEN 1 AND 320)
);
CREATE INDEX IF NOT EXISTS preview_comments_app_idx ON preview_comments (app_id, pr_number, created_at DESC);
CREATE INDEX IF NOT EXISTS preview_comments_account_idx ON preview_comments (account_id);
CREATE INDEX IF NOT EXISTS preview_comments_deployment_idx ON preview_comments (deployment_id);
CREATE INDEX IF NOT EXISTS preview_comments_link_idx ON preview_comments (link_id);
CREATE INDEX IF NOT EXISTS preview_comments_created_idx ON preview_comments (created_at);
CREATE INDEX IF NOT EXISTS preview_comments_due_idx ON preview_comments (next_attempt_at) WHERE github_due;

-- +goose Down
SET LOCAL lock_timeout = '5s';
DROP TABLE IF EXISTS preview_comments;
DROP TABLE IF EXISTS preview_comment_links;
