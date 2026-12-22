CREATE TABLE personal_dashboards (
    guild_id INTEGER NOT NULL,
    user_id INTEGER NOT NULL,
    feeder_id TEXT NOT NULL CHECK (length(feeder_id) BETWEEN 1 AND 48),
    ordering TEXT NOT NULL CHECK (ordering IN ('distance','altitude','callsign','speed','messages','signal')),
    page_size INTEGER NOT NULL CHECK (page_size BETWEEN 1 AND 25),
    radius_nm REAL NOT NULL CHECK (radius_nm = 0 OR radius_nm BETWEEN 1 AND 250),
    altitude_min INTEGER CHECK (altitude_min BETWEEN -2000 AND 100000),
    altitude_max INTEGER CHECK (altitude_max BETWEEN -2000 AND 100000),
    squawk TEXT NOT NULL CHECK (squawk = '' OR squawk GLOB '[0-7][0-7][0-7][0-7]'),
    CHECK (altitude_min <= altitude_max),
    PRIMARY KEY (guild_id, user_id),
    FOREIGN KEY (guild_id) REFERENCES guild_settings(guild_id) ON DELETE CASCADE
);
