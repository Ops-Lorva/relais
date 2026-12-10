-- Automatic survey of a site network: every night at survey_time
-- ("HH:MM", hub time zone), run by box survey_box_id. Empty: never.
-- Validated by the code.
ALTER TABLE site_reseaux ADD COLUMN survey_time TEXT NOT NULL DEFAULT '';
ALTER TABLE site_reseaux ADD COLUMN survey_box_id INTEGER REFERENCES boitiers (id);
