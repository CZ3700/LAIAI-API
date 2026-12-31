-- One ordinary, nonterminal poll. The caller has already obtained the
-- upstream observation. Run under the caller's privileges and transaction.
CREATE FUNCTION laiai_poll_progress(
    p_id bigint, p_task varchar, p_status varchar, p_channel bigint, p_upstream varchar,
    p_owner varchar, p_epoch bigint, p_revision bigint, p_delay_ms bigint, p_updated timestamptz,
    p_observed timestamptz
) RETURNS void LANGUAGE plpgsql SECURITY INVOKER AS $fn$
BEGIN
    IF p_status='queued' THEN
        UPDATE tasks SET poll_attempts=poll_attempts+1, updated_at=p_updated,
                         status='running', started_at=clock_timestamp()
        WHERE id=p_id AND task_id=p_task AND workflow_version=2 AND status='queued'
          AND channel_id=p_channel AND upstream_task_id=p_upstream;
    ELSIF p_status='running' THEN
        UPDATE tasks SET poll_attempts=poll_attempts+1, updated_at=p_updated
        WHERE id=p_id AND task_id=p_task AND workflow_version=2 AND status='running'
          AND channel_id=p_channel AND upstream_task_id=p_upstream;
    ELSE
        RAISE EXCEPTION 'invalid poll phase' USING ERRCODE='22023';
    END IF;
    IF NOT FOUND THEN
        RAISE EXCEPTION 'stale poll parent' USING ERRCODE='LP001';
    END IF;

    -- A lock wait can consume the entire lease. Check both clocks after it.
    PERFORM 1 FROM task_runs WHERE task_id=p_task FOR UPDATE;
    UPDATE task_runs SET phase='running', reason_code='', poll_count=poll_count+1, revision=revision+1,
                         next_due=LEAST(deadline,GREATEST(clock_timestamp(),p_observed)+p_delay_ms * interval '1 ms'),
                         lease_owner='', lease_until=NULL
    WHERE task_id=p_task AND lease_owner=p_owner AND lease_epoch=p_epoch AND revision=p_revision
      AND phase IN ('bound','running') AND unknown_status_count=0 AND callback_enc=''
      AND lease_until>clock_timestamp() AND deadline>clock_timestamp();
    IF NOT FOUND THEN
        RAISE EXCEPTION 'stale poll lease' USING ERRCODE='LP001';
    END IF;
END
$fn$;
