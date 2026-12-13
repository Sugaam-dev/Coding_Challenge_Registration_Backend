-- 014_payment_exceptions_and_refunds.down.sql

DROP INDEX IF EXISTS idx_payment_exceptions_order;
DROP INDEX IF EXISTS idx_payment_exceptions_open;
DROP TABLE IF EXISTS payment_exceptions;
