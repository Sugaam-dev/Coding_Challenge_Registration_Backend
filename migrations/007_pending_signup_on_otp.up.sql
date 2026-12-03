ALTER TABLE otp_verifications
ADD COLUMN IF NOT EXISTS pending_password_hash TEXT,
ADD COLUMN IF NOT EXISTS pending_full_name VARCHAR(150),
ADD COLUMN IF NOT EXISTS pending_phone VARCHAR(30);
