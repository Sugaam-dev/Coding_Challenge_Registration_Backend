ALTER TABLE otp_verifications
DROP COLUMN IF EXISTS pending_password_hash,
DROP COLUMN IF EXISTS pending_full_name,
DROP COLUMN IF EXISTS pending_phone;
