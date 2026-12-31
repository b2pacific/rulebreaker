import { expect, test, type Page } from "@playwright/test";

let errors: string[] = [];
test.beforeEach(({ page }) => {
  errors = [];
  page.on("pageerror", (e) => errors.push(e.message));
  page.on("console", (m) => { if (m.type() === "error" && !m.text().includes("status of 4")) errors.push(m.text()); });
});
test.afterEach(() => expect(errors).toEqual([]));

async function create(page: Page, template: string, name: string) {
  await page.goto("/");
  await page.getByText(template, { exact: true }).click();
  await page.getByLabel("Name").fill(name);
  await page.getByRole("button", { name: "Create" }).click();
  await expect(page.getByRole("tab", { name: "Design" })).toBeVisible();
}
const source = async (page: Page) => (await page.evaluate(() => Object.entries(localStorage).find(([k]) => k.startsWith("rulebreaker.draft"))?.[1])) ?? "";
const parts = (page: Page) => page.getByRole("navigation", { name: "Parts of the rules" });
const findings = (page: Page) => page.getByRole("complementary", { name: "Findings" });

test("finds the loophole, and says when it is closed", async ({ page }) => {
  await create(page, "Login security", "Close it");
  await expect(findings(page)).toContainText("1 way found");
  await expect(findings(page)).toContainText("can be broken with 11 events");
  // Look at a whole day instead of ten minutes.
  await parts(page).getByRole("button", { name: "guessing", exact: true }).click();
  await page.getByLabel("How long").fill("1");
  await page.getByLabel("How long").press("Enter");
  await page.getByLabel("Unit of time").selectOption("days");
  await expect.poll(() => source(page)).toContain("count(login by user where not success, 1d) >= 5");
  await expect(findings(page)).toContainText("No way found");
  await expect(findings(page).getByRole("button", { name: /patient_guessing/ })).toContainText("proved");
  await page.getByRole("button", { name: "Undo" }).click();
  await page.getByRole("button", { name: "Undo" }).click();
  await expect(findings(page)).toContainText("1 way found");
});

test("drags a field into a condition, and outcomes into another order", async ({ page }) => {
  await create(page, "Login security", "Drag");
  await parts(page).getByRole("button", { name: "elsewhere", exact: true }).click();
  await page.locator(".palette .tag", { hasText: "ip" }).dragTo(page.locator(".condition").first());
  await expect.poll(() => source(page)).toMatch(/country not in trusted\s+and ip = ""/);
  await page.getByLabel("Remove this line").last().click();
  await expect.poll(() => source(page)).not.toContain('ip = ""');
  await parts(page).getByRole("button", { name: "challenge" }).dragTo(parts(page).getByRole("button", { name: "lock" }));
  await expect.poll(() => source(page)).toMatch(/outcome challenge[^\n]*\noutcome lock/);
});

test("draws a new rule on the map", async ({ page }) => {
  await create(page, "Login security", "Map");
  await page.getByRole("tab", { name: "Map" }).click();
  const dot = (name: string, side: string) => page.locator(`.react-flow__node[data-id="${name}"] .react-flow__handle-${side}`);
  const from = (await dot("login", "right").boundingBox())!, to = (await dot("lock", "left").boundingBox())!;
  await page.mouse.move(from.x + 5, from.y + 5);
  await page.mouse.down();
  await page.mouse.move(to.x - 40, to.y, { steps: 8 });
  await page.mouse.move(to.x + 5, to.y + 5, { steps: 4 });
  await page.mouse.up();
  await expect.poll(() => source(page)).toMatch(/rule login_lock on login\s+when true\s+then lock/);
  await expect(page.locator('.react-flow__node[data-id="login_lock"]')).toBeVisible();
});

test("renames, and shows mistakes in the text", async ({ page }) => {
  await create(page, "Machines", "Text");
  await parts(page).getByRole("button", { name: "shutdown" }).click();
  await page.getByLabel("Name", { exact: true }).fill("stop");
  await page.getByLabel("Name", { exact: true }).press("Enter");
  await expect.poll(() => source(page)).toMatch(/not got stop, 10m/);
  await parts(page).getByRole("button", { name: "wear" }).click();
  await expect(page.locator(".decision tbody tr")).toHaveCount(3);
  await page.getByRole("button", { name: "+ row" }).click();
  await expect(page.locator(".decision tbody tr")).toHaveCount(4);
  await page.getByRole("tab", { name: "Text" }).click();
  await page.locator(".cm-content").click();
  await page.keyboard.press("ControlOrMeta+End");
  await page.keyboard.type("\nrule x on reading when temprature > 5 then stop");
  await expect(findings(page)).toContainText("did you mean temperature?");
  await expect(page.locator(".cm-lintRange-error")).toHaveCount(1);
  await expect(page.getByRole("button", { name: "Save version" })).toBeDisabled();
});

test("goes from own data to a live rule", async ({ page }) => {
  await create(page, "Your own data", "Own");
  await page.getByRole("button", { name: "Describe an event" }).click();
  await page.getByLabel("Name", { exact: true }).fill("parcel");
  await page.getByLabel("Samples").fill('{"town":"Pune","kg":2.5,"fragile":true}\n{"town":"Kochi","kg":31,"fragile":false}');
  await page.getByRole("button", { name: "Add the event" }).click();
  await expect.poll(() => source(page)).toContain("kg number 0..1000");
  await parts(page).getByRole("button", { name: "Add to Outcomes" }).click();
  await expect(parts(page).getByRole("button", { name: "outcome1" })).toBeVisible();
  await parts(page).getByRole("button", { name: "Add to Rules" }).click();
  await expect.poll(() => source(page)).toMatch(/rule rule1 on parcel\s+when fragile\s+then outcome1/);
  await page.getByLabel("What did you change?").fill("First");
  await page.getByRole("button", { name: "Save version" }).click();
  await page.getByRole("button", { name: "Approve" }).click();
  await page.getByRole("button", { name: "Make live" }).click();
  await page.getByRole("tab", { name: "Live" }).click();
  await page.getByLabel("fragile").selectOption("yes");
  await page.getByRole("button", { name: "Send", exact: true }).click();
  await expect(page.locator(".rows .chip")).toHaveText("outcome1");

  // A stricter draft, tested with a file.
  await page.getByRole("tab", { name: "Design" }).click();
  await page.locator(".palette .tag", { hasText: "kg" }).dragTo(page.locator(".condition").first());
  await expect.poll(() => source(page)).toContain("kg > 0");
  await page.getByRole("tab", { name: "Test" }).click();
  await page.locator("input[type=file]").setInputFiles({ name: "past.jsonl", mimeType: "application/json", buffer: Buffer.from('{"type":"parcel","fields":{"town":"a","kg":0,"fragile":true}}\n{"type":"parcel","fields":{"town":"a","kg":3,"fragile":true}}') });
  await page.getByRole("button", { name: "Run", exact: true }).click();
  await expect(page.getByText("1 decided differently")).toBeVisible();
});

test("says when a promise could not be checked", async ({ page }) => {
  await page.route("**/api/info", async (r) => { const res = await r.fetch(); await r.fulfill({ response: res, json: { ...(await res.json()), model: "script" } }); });
  const unchecked = [{ check: "promise", name: "large", level: "skipped", proven: false, message: "Not checked: it multiplies two values.", took: "1ms" }];
  await page.route("**/api/assist", (r) => r.fulfill({ json: { source: "", changed: ["large"], says: "Done.", broken: [], unchecked, promises: [], checked: true, rounds: 1 } }));
  await create(page, "Your own data", "Unchecked");
  await page.getByRole("tab", { name: "Text" }).click();
  await page.locator(".cm-content").click();
  await page.keyboard.type("event box { w number 0..9 }\noutcome stop\nnever large on box when w * w > 80");
  await expect(findings(page)).toContainText("1 not checked");
  await expect(findings(page)).not.toContainText("No way found");
  await page.getByLabel("Describe a change").fill("Anything");
  await page.getByRole("button", { name: "Suggest" }).click();
  await expect(page.getByRole("dialog")).toContainText("large Not checked");
  await expect(page.getByRole("dialog")).not.toContainText("found no way");
});

test("compares a new version with the live one", async ({ page, request }) => {
  await create(page, "Card payments", "Compare");
  for (const change of [(s: string) => s, (s: string) => s.replace("amount > 50000", "amount > 60000")]) {
    const text = change(((await (await request.get("/api/examples")).json()) as Record<string, string>).payments!);
    await request.post("/api/projects/compare/versions", { data: { source: text, note: "" } });
  }
  await request.post("/api/projects/compare/versions/1/approve");
  await request.put("/api/projects/compare/live", { data: { version: 1 } });
  await page.reload();
  await page.getByRole("tab", { name: "Versions" }).click();
  await expect(page.getByText("Some events get block only with the old version.")).toBeVisible();
  await expect(page.locator(".changes .step").first()).toContainText("payment");
  await page.getByRole("button", { name: "Run silently" }).click();
  await expect(page.locator(".chip", { hasText: "silent" })).toBeVisible();
});
