// REST client with session cookie + CSRF header.

const session = { csrf: "", mode: "local" };

export function setSession(me) {
  session.mode = me.mode;
  session.csrf = me.csrf_token || "";
}

export const sessionMode = () => session.mode;

export async function api(method, path, body) {
  const res = await fetch("/api/v1" + path, {
    method,
    headers: { "Content-Type": "application/json", "X-Actor": "web", "X-CSRF-Token": session.csrf },
    body: body === undefined ? undefined : JSON.stringify(body),
  });
  if (res.status === 401) {
    window.location.href = "/login";
    throw new Error("Сессия завершена");
  }
  const data = await res.json().catch(() => ({}));
  if (!res.ok) {
    const err = new Error((data.error && data.error.message) || res.statusText);
    err.code = data.error && data.error.code;
    throw err;
  }
  return data;
}

/** stream opens the task SSE stream; returns a close function. */
export function stream(taskId, handlers) {
  const es = new EventSource(`/api/v1/tasks/${taskId}/stream`);
  es.addEventListener("task", (e) => handlers.task(JSON.parse(e.data)));
  es.addEventListener("run_event", (e) => handlers.event(JSON.parse(e.data)));
  return () => es.close();
}
