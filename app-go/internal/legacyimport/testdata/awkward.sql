-- Hand-made legacy data with every case the import must handle (spec §13.1). The ids are
-- fixed so that the test can name them. import_test.go lists what each row must become.

INSERT INTO mp_services (path, upstream_url, name) VALUES
  ('ok', 'http://upstream.test/base', 'OK'),
  ('noname', 'http://upstream.test', ''),           -- name: the path is used
  (' spaced ', 'http://upstream.test', 'Spaced'),   -- path trimmed
  ('bad/path', 'http://upstream.test', 'Bad path'), -- not imported, with its scenarios
  ('badurl', 'ftp://upstream.test', 'Bad URL');     -- not imported, with its scenarios

INSERT INTO mp_scenarios (id, name, service, request_method, request_path, request_condition,
  response_code, response_headers, response_body, skip_proxy) VALUES
  -- empty strings, a 0 code and {} headers are unset; no issue
  (1, 'empty-strings', 'ok', '', '', '', 0, '{}', '', false),
  -- normalised: method upper-cased, path trimmed of '/'; headers: a second spelling, a
  -- nameless one, a reserved one dropped; null kept; a number becomes its JSON text
  (2, 'normalise', 'ok', 'get', '/a/b/', NULL, 201,
     '{"X-A": "1", "x-a": "2", "": "", "Content-Length": "3", "X-Null": null, "X-Num": 5}', 'body', false),
  (3, 'bad-condition', 'ok', NULL, NULL, '$request.body ==', NULL, NULL, NULL, false),
  (4, 'good-condition', 'ok', NULL, NULL, '  $request.query.page > "1"  ', NULL, NULL, NULL, false),
  (5, 'template-ok', 'ok', NULL, NULL, NULL, NULL, NULL, '<% TEMPLATE: LiquidJS %>{{ "a" | upcase }}', true),
  (6, 'template-bad', 'ok', NULL, NULL, NULL, NULL, NULL, '<% TEMPLATE: LiquidJS %>{% if %}', true),
  (7, 'skip-without-body', 'ok', NULL, NULL, NULL, 503, NULL, NULL, true),
  (8, 'bad-method', 'ok', 'FETCH', NULL, NULL, NULL, NULL, NULL, false),
  (9, 'code-999', 'ok', NULL, NULL, NULL, 999, NULL, NULL, false),
  (10, ' dup ', 'ok', NULL, NULL, NULL, NULL, NULL, NULL, false),
  (11, 'dup', 'ok', NULL, NULL, NULL, NULL, NULL, NULL, false),     -- renamed "dup (legacy 11)"
  (12, 'headers-not-object', 'ok', NULL, NULL, NULL, NULL, '"text/plain"', NULL, false),
  (13, 'in-spaced', ' spaced ', NULL, NULL, NULL, NULL, NULL, NULL, false),
  (14, 'in-bad-path', 'bad/path', NULL, NULL, NULL, NULL, NULL, NULL, false),
  (15, 'in-bad-url', 'badurl', NULL, NULL, NULL, NULL, NULL, NULL, false),
  (16, '   ', 'ok', NULL, NULL, NULL, NULL, NULL, NULL, false);          -- no name: not imported

INSERT INTO mp_clients (id, name, enabled, condition, token) VALUES
  (1, 'plain', true, '{"ip": "10.0.0.1"}', 'tmck_legacy-token-one'),
  -- two predicates: an "and" of both, with the node's not; disabled
  (2, 'multi', true, '{"ip": "10.0.0.2", "headerMatch": {"header": "X-A", "value": "y"}, "not": true}', NULL),
  -- a node without a predicate is dropped, so no condition is left; disabled
  (3, 'no-predicate', true, '{"not": false, "ip": ""}', NULL),
  -- a lookbehind is not RE2: dropped from the "or"; disabled
  (4, 'bad-regex', true, '{"or": [{"headerRegex": {"header": "X-A", "value": "(?<=a)b"}}, {"ip": "10.0.0.3"}]}', NULL),
  -- every child invalid: the "and" is dropped too
  (5, 'bad-ip-cidr', false, '{"and": [{"ip": "999.1.1.1"}, {"cidr": "10.0.0.0/33"}]}', NULL),
  -- the legacy app trimmed ip: no issue, stays enabled
  (6, 'spaced-ip', true, '{"or": [{"ip": " 10.0.0.4 "}], "not": false}', NULL),
  (7, 'same-token', false, '{"ip": "10.0.0.7"}', 'tmck_legacy-token-one'),
  (8, '', false, NULL, ''),                                  -- named "Legacy client 8", no token
  (9, 'unknown-field', true, '{"ip": "10.0.0.5", "foo": 1}', NULL),
  (10, 'empty-and', true, '{"and": []}', NULL),              -- kept, but empty: disabled
  (11, 'plain', false, NULL, NULL);                          -- renamed "plain (legacy 11)"

INSERT INTO mp_clients_scenarios (client_id, scenario_id) VALUES
  (1, 1), (1, 2),
  (1, 8),   -- scenario not imported (bad method)
  (2, 14);  -- scenario not imported (bad service)

-- Not imported at all.
INSERT INTO mp_users (name, email, password, admin) VALUES ('Legacy', 'legacy@example.com', '$2b$10$x', true);
INSERT INTO mp_options (key, value) VALUES ('anything', '1');
