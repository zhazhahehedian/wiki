import { afterEach, expect, it, vi } from "vitest";
import { apiURL } from "./client";
import { knowledge } from "./knowledge";

afterEach(() => {
  vi.unstubAllGlobals();
  document.cookie = "it_wiki_csrf=; Max-Age=0; path=/";
});

it("requests G-Eval only on explicit evaluation and trace requests", async () => {
  const fetchMock = vi
    .fn()
    .mockImplementation(async () => Response.json({ judge: true }));
  vi.stubGlobal("fetch", fetchMock);
  document.cookie = "it_wiki_csrf=fixture; path=/";
  expect(await knowledge.evalCapabilities()).toEqual({ judge: true });
  expect(fetchMock).toHaveBeenLastCalledWith(
    apiURL("/api/v1/knowledge/eval-capabilities"),
    expect.objectContaining({ method: "GET", credentials: "include" }),
  );
  const expectPOST = (path: string, body: unknown) => {
    expect(fetchMock).toHaveBeenLastCalledWith(
      apiURL(`/api/v1/knowledge/${path}`),
      expect.objectContaining({
        method: "POST",
        credentials: "include",
        headers: expect.objectContaining({ "X-CSRF-Token": "fixture" }),
        body: JSON.stringify(body),
      }),
    );
  };
  await knowledge.startEvalRun("suite");
  expectPOST("eval-suites/suite/runs", { top_k: 5 });
  await knowledge.startEvalRun("suite", 3, true);
  expectPOST("eval-suites/suite/runs", { top_k: 3, judge: true });
  await knowledge.evalTrace("kb", { query: "出差", judge: true });
  expectPOST("bases/kb/eval-trace", { query: "出差", judge: true });
  await knowledge.search(["kb"], "出差");
  expectPOST("test-search", {
    knowledge_base_ids: ["kb"],
    query: "出差",
    top_k: 5,
  });
});
