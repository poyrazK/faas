-- Test users (ADR-20261129091127): a sign-in with a test address's test
-- code, or a test session an admin key minted, is a security event.
SET LOCAL lock_timeout = '5s';

ALTER TABLE gregale_auth.security_events DROP CONSTRAINT security_events_kind_check,
    ADD CONSTRAINT security_events_kind_check CHECK (kind IN ('password_failed', 'code_failed', 'held', 'captcha_pass', 'trusted_pass', 'message_limited', 'new_device_alert', 'released', 'test_user_signed_in'));
