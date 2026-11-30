-- The legacy app's tables (api/database/schema.ts, migrations 0000–0003), as a pg_dump of a
-- production copy shows them, without the schema prefix so that they land in the test's
-- schema. mp_users and mp_options are here to show that they are not read.

CREATE TABLE mp_services (
    path character varying NOT NULL PRIMARY KEY,
    upstream_url character varying NOT NULL,
    name character varying NOT NULL
);

CREATE TABLE mp_scenarios (
    id serial PRIMARY KEY,
    name character varying NOT NULL,
    service character varying NOT NULL REFERENCES mp_services (path) ON UPDATE CASCADE ON DELETE CASCADE,
    request_method character varying,
    request_path character varying,
    request_condition character varying,
    response_code smallint,
    response_headers jsonb,
    response_body character varying,
    skip_proxy boolean DEFAULT false NOT NULL
);

CREATE TABLE mp_clients (
    id serial PRIMARY KEY,
    name character varying NOT NULL,
    enabled boolean DEFAULT true NOT NULL,
    condition jsonb,
    token character varying
);

CREATE TABLE mp_clients_scenarios (
    client_id integer NOT NULL REFERENCES mp_clients (id) ON UPDATE CASCADE ON DELETE CASCADE,
    scenario_id integer NOT NULL REFERENCES mp_scenarios (id) ON UPDATE CASCADE ON DELETE CASCADE,
    PRIMARY KEY (client_id, scenario_id)
);

CREATE TABLE mp_options (
    key character varying NOT NULL PRIMARY KEY,
    value jsonb
);

CREATE TABLE mp_users (
    id serial PRIMARY KEY,
    name character varying NOT NULL,
    email character varying NOT NULL UNIQUE,
    password character varying NOT NULL,
    admin boolean DEFAULT false NOT NULL,
    deleted boolean DEFAULT false NOT NULL
);
