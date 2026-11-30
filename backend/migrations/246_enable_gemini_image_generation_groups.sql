-- Phuket deployment preserves existing administrator-selected image access.
-- Upstream v0.2.19 enables all existing Gemini/Antigravity groups here; this
-- customized migration intentionally does not widen existing group permissions.
-- New capabilities can be enabled explicitly through group management.
SELECT 1;
