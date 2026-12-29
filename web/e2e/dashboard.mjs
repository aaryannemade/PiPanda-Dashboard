// Drives the built app in Chromium against cmd/simulator.
// Usage: bun e2e/dashboard.mjs URL HOME_ASSISTANT_URL OIDC_URL [SCREENSHOT_DIR]
import assert from "node:assert/strict";
import { chromium } from "playwright-core";

const [url, homeAssistant, oidc, screenshots] = process.argv.slice(2);
const browser = await chromium.launch({ executablePath: process.env.CHROMIUM || Bun.which("chromium") });
const problems = [];

async function open(options) {
  const context = await browser.newContext(options);
  const page = await context.newPage();
  page.setDefaultTimeout(15_000);
  page.on("pageerror", (error) => problems.push(`page error: ${error.message}`));
  page.on("console", (message) => {
    // Failed requests are checked through the UI.
    if (message.type() === "error" && !message.text().startsWith("Failed to load resource")) problems.push(message.text());
  });
  await page.goto(url);
  return page;
}

async function signIn(page, email, password) {
  await page.getByLabel("Email").fill(email);
  await page.getByLabel("Password").fill(password);
  await page.getByRole("button", { name: "Sign in" }).click();
}

async function superuserToken() {
  const response = await fetch(`${url}/api/collections/_superusers/auth-with-password`, {
    method: "POST",
    headers: { "Content-Type": "application/json" },
    body: JSON.stringify({ identity: "admin@example.com", password: "password123" }),
  });
  return (await response.json()).token;
}

const shot = async (page, name) => screenshots && page.screenshot({ path: `${screenshots}/${name}.png`, fullPage: true });
const nav = (page, name) => page.getByRole("navigation").getByRole("link", { name }).click();
const card = (page, name) => page.getByRole("region", { name, exact: true });
const step = (name) => console.log(`- ${name}`);

try {
  step("sign-in");
  const page = await open({ viewport: { width: 1280, height: 900 } });
  await signIn(page, "admin@example.com", "wrong-password");
  await page.getByRole("alert").waitFor();
  await shot(page, "sign-in");
  await signIn(page, "admin@example.com", "password123");
  await page.getByText("No printer yet").waitFor();
  await page.getByRole("link", { name: "Open Settings" }).click();

  step("pages have addresses");
  const settings = page.getByRole("heading", { name: "Settings" });
  await settings.waitFor();
  assert.equal(new URL(page.url()).pathname, "/settings");
  await page.reload();
  await settings.waitFor();
  assert.equal(await page.locator('[aria-current="page"]').innerText(), "Settings");
  await page.goBack();
  await page.getByText("No printer yet").waitFor();
  await page.goForward();
  await settings.waitFor();
  await page.goto(`${url}/no-such-page`);
  await page.getByText("No printer yet").waitFor();
  assert.equal(new URL(page.url()).pathname, "/");
  await nav(page, "Settings");

  step("Bambu login with an emailed code");
  const bambu = card(page, "Bambu Lab");
  await bambu.getByLabel("Bambu Lab email or phone number").fill("code@example.com");
  await bambu.getByLabel("Bambu Lab password").fill("bambu-password");
  await bambu.getByRole("button", { name: "Sign in to Bambu Lab" }).click();
  await bambu.getByLabel("Verification code").fill("000000");
  await bambu.getByRole("button", { name: "Verify" }).click();
  await bambu.getByRole("alert").waitFor();
  await bambu.getByLabel("Verification code").fill("123456");
  await bambu.getByRole("button", { name: "Verify" }).click();
  await bambu.getByRole("button", { name: /Workshop/ }).click();
  await bambu.getByRole("button", { name: /Workshop.*Added/ }).waitFor();
  await bambu.getByRole("button", { name: /Office/ }).click();
  await bambu.getByRole("button", { name: /Office.*Added/ }).waitFor();

  step("live updates without polling");
  let dashboardRequests = 0;
  page.on("request", (request) => { if (request.url().endsWith("/dashboard")) dashboardRequests++; });
  await nav(page, "Devices");
  await page.getByRole("heading", { name: "Workshop" }).waitFor();
  await page.getByText("Online", { exact: true }).waitFor();
  const progress = page.getByRole("progressbar", { name: "Print progress" });
  const value = async () => Number(await progress.getAttribute("aria-valuenow"));
  await page.getByText("Printing", { exact: true }).waitFor();
  const before = await value();
  await page.waitForFunction((old) => Number(document.querySelector('[role="progressbar"]').getAttribute("aria-valuenow")) !== old, before);
  await page.waitForTimeout(3000);
  assert.equal(dashboardRequests, 1, "the dashboard is loaded once, then pushed");

  step("camera and print image");
  await page.frameLocator("iframe").getByText("Simulated camera").waitFor();
  await page.waitForFunction(() => document.querySelector('img[alt="Print preview"]')?.naturalWidth > 0);

  // A frame that reloads on every update would restart the video.
  const frame = await page.locator("iframe").elementHandle();
  let frameLoads = 0;
  page.on("request", (request) => { if (request.url().includes("/stream.html")) frameLoads++; });

  step("light and print controls");
  const light = page.getByRole("switch", { name: "Chamber light" });
  await light.click();
  await page.waitForFunction(() => {
    const el = document.querySelector('[aria-label="Chamber light"]');
    return el.getAttribute("aria-checked") === "true" && !el.disabled;
  });
  await page.getByRole("button", { name: "Pause print" }).click();
  await page.getByText("Paused", { exact: true }).waitFor();
  await page.getByRole("button", { name: "Resume print" }).click();
  await page.getByText("Printing", { exact: true }).waitFor();
  assert.equal(await page.getByRole("alert").count(), 0);
  await shot(page, "dashboard");

  step("temperature and fan popups");
  const temperature = page.getByRole("button", { name: "Temperature controls" });
  await temperature.click();
  const popup = page.getByRole("dialog");
  await page.waitForFunction(() => document.activeElement?.textContent === "Close");
  assert.equal(await page.evaluate(() => document.body.style.overflow), "hidden");
  const bed = popup.locator("section", { hasText: "Bed" });
  await bed.getByRole("spinbutton").fill("999");
  await bed.getByRole("spinbutton").evaluate((input) => { input.form.noValidate = true; });
  await bed.getByRole("button", { name: "Set" }).click();
  await bed.getByRole("alert").waitFor();
  await bed.getByRole("spinbutton").fill("55");
  // An update from the printer must not overwrite what is being typed.
  await page.waitForTimeout(2500);
  assert.equal(await bed.getByRole("spinbutton").inputValue(), "55");
  await bed.getByRole("button", { name: "Set" }).click();
  await bed.getByText("Confirmed by printer").waitFor();
  assert.equal(await bed.getByRole("spinbutton").inputValue(), "55");
  await shot(page, "temperature");
  await page.keyboard.press("Escape");
  await popup.waitFor({ state: "detached" });
  await page.waitForFunction(() => document.activeElement?.getAttribute("aria-label") === "Temperature controls");
  assert.equal(await page.evaluate(() => document.body.style.overflow), "");
  await page.getByRole("button", { name: "Fan controls" }).click();
  const aux = popup.locator("section", { hasText: "Aux fan" });
  await aux.getByRole("spinbutton").fill("40");
  await aux.getByRole("button", { name: "Set" }).click();
  await aux.getByText("Confirmed by printer").waitFor();
  await popup.getByRole("button", { name: "Close" }).click();

  step("speed menu and stop confirmation");
  await page.getByRole("button", { name: "Print speed" }).click();
  await page.getByRole("radio", { name: /Sport/ }).click();
  await page.getByRole("button", { name: "Print speed" }).getByText("Sport").waitFor();
  await page.getByRole("button", { name: "Stop print" }).click();
  await page.getByRole("button", { name: "Confirm stopping the print" }).waitFor();
  await page.getByRole("button", { name: "Stop print" }).waitFor();
  await page.getByText("Printing", { exact: true }).waitFor();
  assert.equal(frameLoads, 0, "the camera frame reloaded");
  assert.ok(await frame.evaluate((element) => element.isConnected), "the camera frame was replaced");

  step("printer selector");
  await page.getByLabel("Printer", { exact: true }).selectOption({ label: "Office" });
  await page.getByRole("heading", { name: "Office" }).waitFor();
  await page.getByText("Ready", { exact: true }).waitFor();
  await page.reload();
  await page.getByRole("heading", { name: "Office" }).waitFor();
  assert.equal(await page.getByLabel("Printer", { exact: true }).evaluate((el) => el.selectedOptions[0]?.textContent), "Office");

  step("printer settings");
  await nav(page, "Settings");
  const printers = card(page, "Printers");
  await printers.getByText("Office").click();
  const form = printers.locator("details[open]");
  await form.getByLabel("Connection").selectOption("lan");
  await form.getByLabel("Printer address").fill("not a host/");
  await form.getByRole("button", { name: "Save" }).click();
  await form.getByRole("alert").waitFor();
  await form.getByLabel("Connection").selectOption("cloud");
  await form.getByLabel("Name").fill("Garage");
  await form.getByRole("button", { name: "Save" }).click();
  await form.getByText("Saved.").waitFor();
  await printers.locator("summary", { hasText: "Garage" }).waitFor();
  // A change made elsewhere reloads the list, but keeps unsaved edits.
  await form.getByLabel("Name").fill("Unsaved");
  await page.evaluate(async () => {
    const { token } = JSON.parse(localStorage.getItem("pocketbase_auth"));
    const headers = { Authorization: token, "Content-Type": "application/json" };
    const { items } = await (await fetch("/api/collections/printers/records", { headers })).json();
    const { id } = items.find((printer) => printer.name === "Workshop");
    await fetch(`/api/collections/printers/records/${id}`, { method: "PATCH", headers, body: JSON.stringify({ name: "Workshop 2" }) });
  });
  await printers.locator("summary", { hasText: "Workshop 2" }).waitFor();
  assert.equal(await form.getByLabel("Name").inputValue(), "Unsaved");

  step("Home Assistant and users from PocketBase");
  // The router must leave this link to the browser.
  const opened = page.waitForEvent("popup");
  await card(page, "Users and Home Assistant").getByRole("link", { name: "Open PocketBase" }).click();
  const pocketbase = await opened;
  await pocketbase.waitForURL(/\/_\//);
  await pocketbase.close();
  await shot(page, "settings");
  const token = await superuserToken();
  const create = async (collection, data) => {
    const response = await page.request.post(`${url}/api/collections/${collection}/records`, { headers: { Authorization: token }, data });
    assert.equal(response.status(), 200, await response.text());
    return (await response.json()).id;
  };
  await nav(page, "Devices");
  const lights = page.locator(".light-card .card-open-button");
  await lights.click();
  await page.getByRole("dialog").getByText("Home Assistant is not set up yet", { exact: false }).waitFor();
  await page.keyboard.press("Escape");
  await create("home_assistant", { base_url: homeAssistant, token: "ha-token" });
  await create("home_assistant_entities", { entity_id: "light.desk", group: "light" });
  await lights.click();
  await page.getByRole("dialog").getByText("Desk lamp").waitFor();
  const lamp = page.getByRole("switch", { name: "Desk lamp" });
  const lampWas = await lamp.getAttribute("aria-checked");
  await lamp.click();
  // The lamp reports back late. The switch must show the change at once and keep it.
  await page.waitForTimeout(150);
  assert.notEqual(await lamp.getAttribute("aria-checked"), lampWas, "the switch waits for the lamp");
  await page.waitForFunction((was) => {
    const el = document.querySelector('[aria-label="Desk lamp"]');
    return el && el.getAttribute("aria-checked") !== was && !el.disabled;
  }, lampWas);
  const level = page.getByRole("slider", { name: "Desk lamp brightness" });
  await level.fill("40");
  await page.waitForFunction(() => document.querySelector(".ha-level-control input")?.disabled === false);
  assert.equal(await level.inputValue(), "40");
  await page.keyboard.press("Escape");
  const member = await create("users", { email: "member@example.com", password: "password456", passwordConfirm: "password456", role: "member" });

  step("member account on a phone");
  const phone = await open({ viewport: { width: 390, height: 844 }, isMobile: true, hasTouch: true });
  await signIn(phone, "member@example.com", "password456");
  await phone.getByRole("heading", { name: "Workshop 2" }).waitFor();
  await phone.getByText("Online", { exact: true }).waitFor();
  await phone.waitForFunction(() => document.querySelector('img[alt="Print preview"]')?.naturalWidth > 0);
  await shot(phone, "phone");
  assert.ok(await phone.evaluate(() => document.documentElement.scrollWidth <= innerWidth), "the phone layout scrolls sideways");
  await nav(phone, "Settings");
  await card(phone, "Your account").waitFor();
  assert.equal(await card(phone, "Users and Home Assistant").count(), 0, "a member sees the management card");

  step("removing a user signs them out");
  await page.request.delete(`${url}/api/collections/users/records/${member}`, { headers: { Authorization: token } });
  await phone.reload();
  await phone.getByRole("button", { name: "Sign in" }).waitFor();

  step("sign-out");
  await nav(page, "Settings");
  await page.getByRole("button", { name: "Sign out" }).click();
  await page.getByRole("button", { name: "Sign in" }).waitFor();
  assert.equal((await page.request.get(`${url}/camera/stream.html`)).status(), 401, "the camera is open after sign-out");
  await signIn(page, "admin@example.com", "password123");
  await card(page, "Printers").getByText("Garage").waitFor();
  await nav(page, "Devices");
  await page.getByText("Online", { exact: true }).waitFor();

  step("sign-in through a provider");
  const configure = async (data) => {
    const response = await page.request.patch(`${url}/api/collections/users`, { headers: { Authorization: token }, data });
    assert.equal(response.status(), 200, await response.text());
  };
  const endpoint = (name) => `${oidc}/${name}/`;
  await configure({ oauth2: { enabled: true, providers: [{
    name: "oidc", displayName: "Authentik", clientId: "pipanda", clientSecret: "oidc-secret", pkce: true,
    authURL: endpoint("authorize"), tokenURL: endpoint("token"), userInfoURL: endpoint("userinfo"),
  }] } });
  await nav(page, "Settings");
  await page.getByRole("button", { name: "Sign out" }).click();
  const provider = page.getByRole("button", { name: "Sign in with Authentik" });
  await provider.waitFor();
  await shot(page, "sign-in-provider");
  // A popup that was closed must not block the next attempt.
  await page.context().route(`${oidc}/**`, (route) => route.fulfill({ body: "closed" }));
  const abandoned = page.waitForEvent("popup");
  await provider.click();
  await (await abandoned).close();
  await page.context().unroute(`${oidc}/**`);
  await provider.click();
  await card(page, "Your account").getByText("sso@example.com").waitFor();
  await card(page, "Your account").getByText("Admin", { exact: true }).waitFor();
  await configure({ passwordAuth: { enabled: false } });
  await page.getByRole("button", { name: "Sign out" }).click();
  await provider.waitFor();
  assert.equal(await page.getByLabel("Password").count(), 0, "the password form shows although it is off");

  assert.deepEqual(problems, []);
  console.log("Browser test passed");
} catch (error) {
  for (const [i, page] of browser.contexts().flatMap((context) => context.pages()).entries()) await shot(page, `failed-${i}`);
  throw error;
} finally {
  await browser.close();
}
