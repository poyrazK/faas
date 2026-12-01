-- Legacy passwords (ADR-20261130090000 slices 2-3). A row marks an imported
-- user who has no password of their own yet. GoTrue gives a user created
-- without a password a random one, so the row keeps that placeholder hash
-- and counts only while auth.users.encrypted_password still equals it: once
-- the user sets a password any way, the row is inert. A digest in a format
-- GoTrue cannot verify (Clerk's or Django's PBKDF2, salted SHA, scrypt) is
-- kept with it until the first sign-in: the front checks the password
-- against it, sets the password through GoTrue (stored as bcrypt) and clears
-- the digest. The row stays, inert: a re-run of the import reads it as the
-- record that the user was imported whole (admin.mjs refusalCode), so it
-- must not be deleted. Without a digest the old provider is asked instead.
-- reset_sent_at records the reset link send-resets mailed, so a re-run
-- reaches only the users left. Rows go with their user. Only the auth owner
-- reads or writes the table.
SET LOCAL lock_timeout = '5s';

CREATE TABLE gregale_auth.legacy_passwords (
  user_id uuid PRIMARY KEY REFERENCES auth.users (id) ON DELETE CASCADE,
  hasher text CHECK (hasher IN ('pbkdf2_sha256', 'pbkdf2_sha256_django', 'pbkdf2_sha512', 'sha256', 'sha512', 'sha256_salted', 'sha512_salted', 'md5', 'scrypt')),
  digest text CHECK (length(digest) BETWEEN 1 AND 1024),
  placeholder text NOT NULL CHECK (length(placeholder) <= 255),
  reset_sent_at timestamptz,
  created_at timestamptz NOT NULL DEFAULT now(),
  CHECK ((hasher IS NULL) = (digest IS NULL))
);
REVOKE ALL ON gregale_auth.legacy_passwords FROM PUBLIC;
