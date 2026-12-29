-- A window and its physical model mapping must be read under one generation.
CREATE OR REPLACE TRIGGER gateway_route_context
    AFTER INSERT OR DELETE OR UPDATE OF model, context_length ON model_meta
    FOR EACH ROW EXECUTE FUNCTION laiai_route_changed('config');
