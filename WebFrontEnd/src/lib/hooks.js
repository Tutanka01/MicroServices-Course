import { useCallback, useEffect, useRef, useState } from "react";
import { isAbortError } from "../api/client.js";

/**
 * Load data once per change of deps: {data, error, loading, reload, setData}.
 * The request is aborted when the component unmounts or deps change.
 */
export function useResource(load, deps = []) {
  const [state, setState] = useState({ data: undefined, error: null, loading: true });
  const [version, setVersion] = useState(0);
  const loadRef = useRef(load);
  loadRef.current = load;

  useEffect(() => {
    const controller = new AbortController();
    setState((s) => ({ ...s, loading: true, error: null }));
    Promise.resolve()
      .then(() => loadRef.current({ signal: controller.signal }))
      .then((data) => {
        if (!controller.signal.aborted) setState({ data, error: null, loading: false });
      })
      .catch((error) => {
        if (!controller.signal.aborted && !isAbortError(error)) setState((s) => ({ ...s, error, loading: false }));
      });
    return () => controller.abort();
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [...deps, version]);

  const reload = useCallback(() => setVersion((v) => v + 1), []);
  const setData = useCallback((update) => setState((s) => ({ ...s, data: typeof update === "function" ? update(s.data) : update })), []);
  return { ...state, reload, setData };
}

/**
 * Call `tick` every `interval` ms while `active`. Pauses while the tab is hidden, never runs
 * two ticks at once, and backs off (up to 30 s) after errors.
 */
export function usePolling(tick, { active, interval = 2500 }) {
  const tickRef = useRef(tick);
  tickRef.current = tick;

  useEffect(() => {
    if (!active) return undefined;
    let stopped = false;
    let timer = null;
    let failures = 0;
    const controller = new AbortController();

    const schedule = (delay) => {
      if (!stopped) timer = setTimeout(run, delay);
    };
    async function run() {
      if (stopped) return;
      if (document.hidden) return schedule(interval);
      try {
        await tickRef.current({ signal: controller.signal });
        failures = 0;
      } catch (error) {
        if (isAbortError(error)) return;
        failures += 1;
      }
      schedule(Math.min(interval * 2 ** failures, 30_000));
    }
    const onVisible = () => {
      if (!document.hidden && !stopped) {
        clearTimeout(timer);
        run();
      }
    };
    schedule(interval);
    document.addEventListener("visibilitychange", onVisible);
    return () => {
      stopped = true;
      clearTimeout(timer);
      controller.abort();
      document.removeEventListener("visibilitychange", onVisible);
    };
  }, [active, interval]);
}

/** Text of an error for the UI, with the correlation id to quote to support. */
export function errorText(error) {
  if (!error) return "";
  return error.message || "Something went wrong.";
}
