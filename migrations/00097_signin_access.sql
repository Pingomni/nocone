-- +goose Up
-- Who gets access to which tenant when they sign in through the identity provider. Like
-- user_tenant_access, this spans tenants and is only for platform administrators, so it has no
-- row-level security.
CREATE TABLE signin_access_rules (
    id             uuid PRIMARY KEY DEFAULT gen_random_uuid(),
    match          text NOT NULL CHECK (match IN ('person', 'group', 'everyone')),
    value          text NOT NULL DEFAULT '' CHECK (length(value) <= 300),
    label          text NOT NULL DEFAULT '' CHECK (length(label) <= 100),
    tenant_id      uuid NOT NULL REFERENCES tenants (id) ON DELETE CASCADE,
    role           text NOT NULL CHECK (role IN ('admin', 'operator', 'viewer')),
    custom_role_id uuid REFERENCES roles (id) ON DELETE CASCADE,
    scoped         boolean NOT NULL DEFAULT false,
    group_ids      uuid[] NOT NULL DEFAULT '{}',
    created_by_name text NOT NULL DEFAULT '',
    created_at     timestamptz NOT NULL DEFAULT now(),
    CHECK (custom_role_id IS NULL OR role = 'viewer'),
    CHECK (NOT scoped OR role <> 'admin'),
    UNIQUE (match, value, tenant_id)
);
-- The rule that gave someone their access, or none when a person did. Access a rule gave in another
-- tenant goes when the rule does.
ALTER TABLE users ADD COLUMN access_rule_id uuid REFERENCES signin_access_rules (id) ON DELETE SET NULL,
    ADD COLUMN access_by_rules boolean NOT NULL DEFAULT false;
ALTER TABLE user_tenant_access
    ADD COLUMN rule_id        uuid REFERENCES signin_access_rules (id) ON DELETE CASCADE,
    ADD COLUMN custom_role_id uuid REFERENCES roles (id) ON DELETE SET NULL,
    ADD COLUMN scoped         boolean NOT NULL DEFAULT false,
    ADD COLUMN group_ids      uuid[] NOT NULL DEFAULT '{}';
-- A home tenant's access mustn't outlive its rule, however the rule went.
-- +goose StatementBegin
CREATE FUNCTION signin_rule_gone() RETURNS trigger LANGUAGE plpgsql AS $$
BEGIN
    DELETE FROM sessions WHERE user_id IN (SELECT id FROM users WHERE access_rule_id = OLD.id UNION SELECT user_id FROM user_tenant_access WHERE rule_id = OLD.id);
    DELETE FROM api_tokens WHERE user_id IN (SELECT id FROM users WHERE access_rule_id = OLD.id);
    DELETE FROM user_group_access WHERE user_id IN (SELECT id FROM users WHERE access_rule_id = OLD.id);
    DELETE FROM user_device_access WHERE user_id IN (SELECT id FROM users WHERE access_rule_id = OLD.id);
    UPDATE users SET role = 'viewer', custom_role_id = NULL, scoped = true, updated_at = now() WHERE access_rule_id = OLD.id;
    RETURN OLD;
END $$;
-- +goose StatementEnd
CREATE TRIGGER signin_rule_gone BEFORE DELETE ON signin_access_rules FOR EACH ROW EXECUTE FUNCTION signin_rule_gone();

-- +goose Down
DROP TRIGGER signin_rule_gone ON signin_access_rules;
DROP FUNCTION signin_rule_gone();
ALTER TABLE user_tenant_access DROP COLUMN rule_id, DROP COLUMN custom_role_id, DROP COLUMN scoped, DROP COLUMN group_ids;
ALTER TABLE users DROP COLUMN access_rule_id, DROP COLUMN access_by_rules;
DROP TABLE signin_access_rules;
