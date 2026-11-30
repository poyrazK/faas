-- Legacy passwords (ADR-20261130090000 slice 2). An imported user whose
-- password digest is in a format GoTrue cannot verify (Clerk's or Django's
-- PBKDF2, salted SHA, scrypt) keeps it here until their first sign-in: the
-- front checks the password against it, sets the password through GoTrue
-- (stored as bcrypt) and deletes the row. Rows go with their user. Only the
-- auth owner reads or writes the table.
SET LOCAL lock_timeout = '5s';

CREATE TABLE gregale_auth.legacy_passwords (
  user_id uuid PRIMARY KEY REFERENCES auth.users (id) ON DELETE CASCADE,
  hasher text NOT NULL CHECK (hasher IN ('pbkdf2_sha256', 'pbkdf2_sha256_django', 'pbkdf2_sha512', 'sha256', 'sha512', 'sha256_salted', 'sha512_salted', 'md5', 'scrypt')),
  digest text NOT NULL CHECK (length(digest) BETWEEN 1 AND 1024),
  created_at timestamptz NOT NULL DEFAULT now()
);
REVOKE ALL ON gregale_auth.legacy_passwords FROM PUBLIC;
