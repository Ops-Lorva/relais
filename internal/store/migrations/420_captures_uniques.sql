-- A single capture kept per tool execution and per box: two
-- concurrent drops of the same execution no longer both go through
-- (the second is refused with 409). Any duplicates already in the database are
-- kept, their outil_id suffixed with "#doublon-<id>": no row
-- removed.
UPDATE captures SET outil_id = outil_id || '#doublon-' || id
	WHERE outil_id IS NOT NULL
	AND id NOT IN (SELECT MIN(id) FROM captures WHERE outil_id IS NOT NULL GROUP BY outil_id, boitier_id);
CREATE UNIQUE INDEX captures_outil_boitier ON captures (outil_id, boitier_id);
