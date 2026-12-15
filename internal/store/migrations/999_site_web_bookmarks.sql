-- Web bookmarks of a site: addresses offered by the Web tab of the boxes
-- of the site, whatever the box or the account. url: canonical form of
-- an opening of the tab (agentproto.CibleWeb: http or https, private
-- literal address), validated by the code. Removal through retired_at.
CREATE TABLE site_web_bookmarks (
	id         INTEGER PRIMARY KEY,
	site_id    INTEGER NOT NULL REFERENCES sites (id),
	name       TEXT NOT NULL DEFAULT '',
	url        TEXT NOT NULL,
	created_by INTEGER,
	created_at INTEGER NOT NULL,
	retired_at INTEGER
);
CREATE INDEX site_web_bookmarks_site ON site_web_bookmarks (site_id);
