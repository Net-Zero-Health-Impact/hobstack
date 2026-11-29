-- The project's category (e.g. Work, Personal), for the filters and grouping in the project list; '' = no category
ALTER TABLE projects ADD COLUMN category TEXT NOT NULL DEFAULT '';
