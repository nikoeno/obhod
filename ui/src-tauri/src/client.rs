//! Typed calls for every control API endpoint (`api/desktop/API.md`) and the mapping of error
//! bodies to [`ApiError`].
//!
//! `state`, `routes` and `processes` are passed through as validated JSON: their field names are
//! the engine's Go names (`Snapshot.Routes`, ...) and the frontend owns their TypeScript types.
//! The small, stable payloads (version, logs, servers, acknowledgements) are real structs, so a
//! malformed engine answer is rejected here instead of reaching the webview.

use serde::{Deserialize, Serialize};
use serde_json::{json, Value};

use crate::error::ApiError;
use crate::http::{Client, ClientError, Response};

const API: &str = "/api/v1";

/// `GET /version`.
#[derive(Debug, Clone, PartialEq, Serialize, Deserialize)]
#[serde(rename_all = "camelCase")]
pub struct Version {
    pub splitter: String,
    pub sing_box: String,
    pub desync: String,
    pub api: String,
}

/// `GET /logs?name=`.
#[derive(Debug, Clone, PartialEq, Serialize, Deserialize)]
pub struct Logs {
    pub name: String,
    pub lines: Vec<String>,
}

/// A stored detour server. The engine never returns a secret; host and port come back in full.
#[derive(Debug, Clone, PartialEq, Serialize, Deserialize)]
#[serde(rename_all = "camelCase")]
pub struct Server {
    pub id: String,
    pub name: String,
    pub protocol: String,
    pub engine: String,
    pub host: String,
    pub port: u16,
    pub active: bool,
    pub added_at: String,
    /// The owning subscription's id, `""` for a server the user added by hand (added 2026-11-08).
    #[serde(default)]
    pub subscription_id: String,
    /// The provider no longer lists this server; it stays while it is the active one (decision 50).
    #[serde(default)]
    pub stale: bool,
}

/// Data use of a subscription (`subscription-userinfo`). `total` 0 is unlimited; the zero time in `expire` is no expiry.
#[derive(Debug, Clone, PartialEq, Serialize, Deserialize)]
pub struct SubscriptionUsage {
    pub upload: u64,
    pub download: u64,
    pub total: u64,
    pub expire: String,
}

/// What the last successful update found.
#[derive(Debug, Clone, Default, PartialEq, Serialize, Deserialize)]
#[serde(rename_all = "camelCase")]
pub struct SubscriptionCounts {
    pub servers: u32,
    pub skipped_unsupported: u32,
    pub skipped_invalid: u32,
    pub skipped_duplicate: u32,
    pub truncated: u32,
    pub ignored: u32,
}

/// A subscription (`GET /subscriptions`). It never has the URL: the engine does not return it.
/// `state` is `idle` or `updating`; `last_error` is `""` or a code the UI knows a sentence for.
#[derive(Debug, Clone, PartialEq, Serialize, Deserialize)]
#[serde(rename_all = "camelCase")]
pub struct Subscription {
    pub id: String,
    pub name: String,
    pub host: String,
    pub added_at: String,
    pub state: String,
    pub auto_update: bool,
    pub interval_hours: u32,
    pub last_attempt_at: String,
    pub last_success_at: String,
    pub next_update_at: String,
    pub last_error: String,
    pub usage: Option<SubscriptionUsage>,
    pub counts: SubscriptionCounts,
}

/// `POST /servers/test` answer. `code` is `""`, `invalid_input` or `unsupported_protocol`.
#[derive(Debug, Clone, PartialEq, Serialize, Deserialize)]
pub struct ServerTest {
    pub ok: bool,
    pub protocol: String,
    pub code: String,
}

/// `POST /servers/{id}/activate` answer.
#[derive(Debug, Clone, PartialEq, Serialize, Deserialize)]
pub struct Activated {
    pub ok: bool,
    pub active: String,
    pub reloaded: bool,
}

/// `{ "ok": true, ... }` answers of connect, disconnect, check-now, shutdown, delete.
#[derive(Debug, Clone, PartialEq, Serialize, Deserialize)]
pub struct Ack {
    pub ok: bool,
    #[serde(default, skip_serializing_if = "Option::is_none")]
    pub state: Option<String>,
    #[serde(default, skip_serializing_if = "Option::is_none")]
    pub checking: Option<bool>,
}

/// A per-site rule (`GET /sites`, answer of `POST /sites`). `action` is `direct`, `desync`, `tunnel` or `block`.
#[derive(Debug, Clone, PartialEq, Serialize, Deserialize)]
#[serde(rename_all = "camelCase")]
pub struct SiteRule {
    pub domain: String,
    pub action: String,
    pub added_at: String,
}

/// The actions a rule can have. "No rule" is made by deleting the rule.
pub const SITE_ACTIONS: [&str; 4] = ["direct", "desync", "tunnel", "block"];

/// Fixed sentences for failed site calls. The engine's own sentences are the same; these replace
/// whatever came back, so the answer to a site call never carries anything but a fixed sentence
/// (never the domain the user typed).
const SITE_INVALID: &str = "That is not a plain site name. Enter only the name, for example example.com.";
const SITE_LIMIT: &str = "The list of site rules is full. Remove a rule first.";
const SITE_NOT_FOUND: &str = "There is no rule for that site.";
const SITE_BAD_REQUEST: &str = "The engine did not accept this site rule.";

/// One tried preset of a search: how many of the searched sites it reached. Catalogue id and counts only.
#[derive(Debug, Clone, PartialEq, Serialize, Deserialize)]
pub struct DesyncTry {
    pub preset: String,
    pub fixed: u32,
    pub total: u32,
}

/// The last finished search of this run (`GET /desync`, `lastSearch`).
#[derive(Debug, Clone, PartialEq, Serialize, Deserialize)]
pub struct DesyncSearch {
    pub at: String,
    pub tried: Vec<DesyncTry>,
    pub chosen: String,
    pub outcome: String,
}

/// `GET /desync` and the answer of `POST /desync`. `mode` is `preset`, `auto` or `custom`.
#[derive(Debug, Clone, PartialEq, Serialize, Deserialize)]
#[serde(rename_all = "camelCase")]
pub struct Desync {
    pub mode: String,
    pub preset: String,
    pub searching: bool,
    pub last_search: Option<DesyncSearch>,
}

/// An entry of `GET /desync/presets`.
#[derive(Debug, Clone, PartialEq, Serialize, Deserialize)]
pub struct DesyncPreset {
    pub id: String,
    pub name: String,
    pub description: String,
}

/// `POST /desync/search` answer.
#[derive(Debug, Clone, PartialEq, Serialize, Deserialize)]
pub struct DesyncStarted {
    pub ok: bool,
    pub searching: bool,
}

/// Fixed sentences for failed subscription calls. They replace whatever the engine sent, so an answer
/// can never carry text that quotes the pasted address (the URL is a secret). The one exception is
/// the engine's "too long" sentence, which is fixed too.
const SUB_INVALID: &str = "Use the subscription's https:// address, without a user name or password.";
const SUB_TOO_LONG: &str = "The subscription URL is too long.";
const SUB_ENCRYPTED: &str = "This is an encrypted Happ link. Ask your provider for the plain subscription URL.";
const SUB_DUPLICATE: &str = "This subscription is already in the list.";
const SUB_LIMIT: &str = "You can add up to 5 subscriptions. Remove one first.";
const SUB_BUSY: &str = "This subscription cannot be changed now. It may be updating, in use, or the engine is busy.";
const SUB_NOT_FOUND: &str = "This subscription is no longer in the list.";
const SUB_BAD_REQUEST: &str = "The engine did not accept this subscription request.";
const SUB_TOO_LARGE: &str = "The subscription request is too large.";

/// What `POST /servers/test` takes: exactly one of the two.
#[derive(Debug, Clone, PartialEq, Serialize, Deserialize)]
#[serde(rename_all = "camelCase", deny_unknown_fields)]
pub struct TestRequest {
    #[serde(default, skip_serializing_if = "Option::is_none")]
    pub id: Option<String>,
    #[serde(default, skip_serializing_if = "Option::is_none")]
    pub input: Option<String>,
}

/// The control API as seen from Rust. Cheap to clone.
#[derive(Clone, Debug)]
pub struct Api {
    client: Client,
}

fn client_error(e: ClientError) -> ApiError {
    match e {
        ClientError::Timeout => ApiError::engine_unreachable("The engine did not answer in time."),
        ClientError::Unreachable => ApiError::engine_unreachable("The engine is not running."),
        ClientError::Protocol(_) => ApiError::engine_unreachable("The engine sent an answer the app cannot read."),
        ClientError::Status(r) => error_from_response(&r),
    }
}

/// Maps a non-2xx response to an [`ApiError`].
///
/// 401 has an empty body by contract: the engine does not accept our token, which means it is not
/// the process we started (or is a stale one), so it counts as unreachable. Other bodies are
/// `{error, code, commands?}`; anything else is mapped from the status.
pub fn error_from_response(r: &Response) -> ApiError {
    if r.status == 401 {
        return ApiError::engine_unreachable("The engine did not accept the app's access.");
    }
    #[derive(Deserialize)]
    struct Body {
        error: String,
        code: String,
        #[serde(default)]
        commands: Option<Vec<String>>,
    }
    if let Ok(b) = serde_json::from_slice::<Body>(&r.body) {
        if !b.code.is_empty() {
            return ApiError { code: b.code, message: b.error, commands: b.commands, details: None };
        }
    }
    match r.status {
        503 => ApiError::engine_unreachable("The engine is not running."),
        403 => ApiError::new("forbidden", "The engine refused the request."),
        404 => ApiError::new("not_found", "Not found."),
        _ => ApiError::internal(),
    }
}

fn parse<T: for<'de> Deserialize<'de>>(r: &Response) -> Result<T, ApiError> {
    serde_json::from_slice(&r.body).map_err(|_| ApiError::engine_unreachable("The engine sent an answer the app cannot read."))
}

impl Api {
    pub fn new(client: Client) -> Self {
        Self { client }
    }

    async fn raw(&self, method: &str, path: &str, body: Option<&Value>) -> Result<Response, ApiError> {
        let bytes = match body {
            Some(v) => Some(serde_json::to_vec(v).map_err(|_| ApiError::internal())?),
            None => None,
        };
        let r = self.client.send(method, &format!("{API}{path}"), bytes.as_deref()).await.map_err(client_error)?;
        if (200..300).contains(&r.status) {
            Ok(r)
        } else {
            Err(error_from_response(&r))
        }
    }

    async fn json(&self, method: &str, path: &str, body: Option<&Value>) -> Result<Value, ApiError> {
        let r = self.raw(method, path, body).await?;
        parse(&r)
    }

    pub async fn state(&self) -> Result<Value, ApiError> {
        self.json("GET", "/state", None).await
    }

    pub async fn routes(&self) -> Result<Value, ApiError> {
        self.json("GET", "/routes", None).await
    }

    pub async fn processes(&self) -> Result<Value, ApiError> {
        self.json("GET", "/processes", None).await
    }

    /// `name` is `splitter`, `sing-box` or `desync`; anything else is rejected here.
    pub async fn logs(&self, name: &str) -> Result<Logs, ApiError> {
        if !matches!(name, "splitter" | "sing-box" | "desync") {
            return Err(ApiError::bad_request("Unknown log."));
        }
        parse(&self.raw("GET", &format!("/logs?name={name}"), None).await?)
    }

    pub async fn version(&self) -> Result<Version, ApiError> {
        parse(&self.raw("GET", "/version", None).await?)
    }

    pub async fn connect(&self) -> Result<Ack, ApiError> {
        parse(&self.raw("POST", "/connect", None).await?)
    }

    pub async fn disconnect(&self) -> Result<Ack, ApiError> {
        parse(&self.raw("POST", "/disconnect", None).await?)
    }

    /// `domains` empty or `None` checks everything.
    pub async fn check_now(&self, domains: Option<Vec<String>>) -> Result<Ack, ApiError> {
        let body = match domains {
            Some(d) if !d.is_empty() => json!({ "domains": d }),
            _ => json!({}),
        };
        parse(&self.raw("POST", "/check-now", Some(&body)).await?)
    }

    pub async fn shutdown(&self) -> Result<Ack, ApiError> {
        parse(&self.raw("POST", "/shutdown", None).await?)
    }

    pub async fn servers(&self) -> Result<Vec<Server>, ApiError> {
        parse(&self.raw("GET", "/servers", None).await?)
    }

    /// The pasted `input` goes into the request body only; it is never logged or returned.
    pub async fn add_server(&self, input: &str, name: Option<&str>) -> Result<Server, ApiError> {
        let body = match name.filter(|n| !n.is_empty()) {
            Some(n) => json!({ "input": input, "name": n }),
            None => json!({ "input": input }),
        };
        parse(&self.raw("POST", "/servers", Some(&body)).await?)
    }

    pub async fn activate_server(&self, id: &str) -> Result<Activated, ApiError> {
        let id = server_id(id)?;
        parse(&self.raw("POST", &format!("/servers/{id}/activate"), None).await?)
    }

    pub async fn delete_server(&self, id: &str) -> Result<Ack, ApiError> {
        let id = server_id(id)?;
        parse(&self.raw("DELETE", &format!("/servers/{id}"), None).await?)
    }

    /// `GET /sites`: the user's rules, sorted by domain.
    pub async fn sites(&self) -> Result<Vec<SiteRule>, ApiError> {
        parse(&self.raw("GET", "/sites", None).await?)
    }

    /// `POST /sites` (upsert). The domain is sent in the body only; it is never logged or echoed.
    pub async fn set_site(&self, domain: &str, action: &str) -> Result<SiteRule, ApiError> {
        let domain = site_domain(domain)?;
        if !SITE_ACTIONS.contains(&action) {
            return Err(ApiError::bad_request(SITE_BAD_REQUEST));
        }
        let body = json!({ "domain": domain, "action": action });
        parse(&self.raw("POST", "/sites", Some(&body)).await.map_err(site_error)?)
    }

    /// `DELETE /sites/{domain}`: back to the automatic behaviour.
    pub async fn delete_site(&self, domain: &str) -> Result<Ack, ApiError> {
        let domain = site_domain(domain)?;
        parse(&self.raw("DELETE", &format!("/sites/{}", path_segment(domain)), None).await.map_err(site_error)?)
    }

    /// `GET /desync`: the choice, the preset in use and the last search.
    pub async fn desync(&self) -> Result<Desync, ApiError> {
        parse(&self.raw("GET", "/desync", None).await?)
    }

    /// `GET /desync/presets`: the catalogue in display order.
    pub async fn desync_presets(&self) -> Result<Vec<DesyncPreset>, ApiError> {
        parse(&self.raw("GET", "/desync/presets", None).await?)
    }

    /// `POST /desync`: `preset` is `auto`, `custom` or a catalogue id. Checked here (lowercase letters,
    /// digits and `-`, at most 64) so nothing else is sent; the engine knows the ids.
    pub async fn set_desync(&self, preset: &str) -> Result<Desync, ApiError> {
        if !desync_id_ok(preset) {
            return Err(ApiError::new("invalid_input", DESYNC_INVALID));
        }
        let body = json!({ "preset": preset });
        parse(&self.raw("POST", "/desync", Some(&body)).await.map_err(desync_error)?)
    }

    /// `POST /desync/search`: starts a search now (202). Progress arrives as `desync` events.
    pub async fn start_desync_search(&self) -> Result<DesyncStarted, ApiError> {
        parse(&self.raw("POST", "/desync/search", None).await?)
    }

    /// `GET /subscriptions`: oldest first, `[]` when none.
    pub async fn subscriptions(&self) -> Result<Vec<Subscription>, ApiError> {
        parse(&self.raw("GET", "/subscriptions", None).await.map_err(subscription_error)?)
    }

    /// `POST /subscriptions` (202, `state: "updating"`; the result arrives as a `subscription` event).
    /// The URL goes into the request body only; it is never logged, returned or put in an error.
    pub async fn add_subscription(&self, url: &str, name: Option<&str>, auto_update: Option<bool>) -> Result<Subscription, ApiError> {
        if url.trim().is_empty() {
            return Err(ApiError::bad_request(SUB_BAD_REQUEST));
        }
        let mut body = serde_json::Map::new();
        body.insert("url".into(), Value::String(url.to_string()));
        if let Some(n) = name.filter(|n| !n.is_empty()) {
            body.insert("name".into(), Value::String(n.to_string()));
        }
        if let Some(a) = auto_update {
            body.insert("autoUpdate".into(), Value::Bool(a));
        }
        parse(&self.raw("POST", "/subscriptions", Some(&Value::Object(body))).await.map_err(subscription_error)?)
    }

    /// `PATCH /subscriptions/{id}`. `name: Some("")` goes back to the provider's title; `None` leaves it.
    /// At least one of the two fields is needed (checked here).
    pub async fn edit_subscription(&self, id: &str, name: Option<&str>, auto_update: Option<bool>) -> Result<Subscription, ApiError> {
        let id = subscription_id(id)?;
        let mut body = serde_json::Map::new();
        if let Some(n) = name {
            body.insert("name".into(), Value::String(n.to_string()));
        }
        if let Some(a) = auto_update {
            body.insert("autoUpdate".into(), Value::Bool(a));
        }
        if body.is_empty() {
            return Err(ApiError::bad_request(SUB_BAD_REQUEST));
        }
        parse(&self.raw("PATCH", &format!("/subscriptions/{id}"), Some(&Value::Object(body))).await.map_err(subscription_error)?)
    }

    /// `POST /subscriptions/{id}/refresh` (202). `busy` when it is already updating.
    pub async fn refresh_subscription(&self, id: &str) -> Result<Subscription, ApiError> {
        let id = subscription_id(id)?;
        parse(&self.raw("POST", &format!("/subscriptions/{id}/refresh"), None).await.map_err(subscription_error)?)
    }

    /// `DELETE /subscriptions/{id}`: the subscription and all its servers.
    pub async fn delete_subscription(&self, id: &str) -> Result<Ack, ApiError> {
        let id = subscription_id(id)?;
        parse(&self.raw("DELETE", &format!("/subscriptions/{id}"), None).await.map_err(subscription_error)?)
    }

    pub async fn test_server(&self, req: &TestRequest) -> Result<ServerTest, ApiError> {
        if req.id.is_some() == req.input.is_some() {
            return Err(ApiError::bad_request("Send either an id or an input."));
        }
        let body = serde_json::to_value(req).map_err(|_| ApiError::internal())?;
        parse(&self.raw("POST", "/servers/test", Some(&body)).await?)
    }
}

const DESYNC_INVALID: &str = "That is not a desync preset. Use auto or an id from the preset list.";

fn desync_id_ok(id: &str) -> bool {
    !id.is_empty() && id.len() <= 64 && id.bytes().all(|b| b.is_ascii_lowercase() || b.is_ascii_digit() || b == b'-')
}

/// A desync call that fails with `invalid_input` always shows the fixed sentence.
fn desync_error(mut e: ApiError) -> ApiError {
    if e.code == "invalid_input" {
        e.message = DESYNC_INVALID.to_string();
    }
    e
}

/// Replaces the message of every subscription call error by a fixed sentence (see the constants).
/// Codes the Rust side or the transport produce (`engine_unreachable`, ...) keep their own fixed text.
fn subscription_error(mut e: ApiError) -> ApiError {
    let fixed = match e.code.as_str() {
        "invalid_input" if e.message == SUB_TOO_LONG => SUB_TOO_LONG,
        "invalid_input" => SUB_INVALID,
        "subscription_encrypted" => SUB_ENCRYPTED,
        "duplicate" => SUB_DUPLICATE,
        "limit_reached" => SUB_LIMIT,
        "busy" => SUB_BUSY,
        "not_found" => SUB_NOT_FOUND,
        "bad_request" => SUB_BAD_REQUEST,
        "too_large" => SUB_TOO_LARGE,
        "engine_unreachable" | "forbidden" | "permission_denied" => return e,
        _ => "Something went wrong.",
    };
    e.message = fixed.to_string();
    e.commands = None;
    e.details = None;
    e
}

/// Replaces the message of the codes site calls can fail with by a fixed sentence.
fn site_error(mut e: ApiError) -> ApiError {
    let fixed = match e.code.as_str() {
        "invalid_input" => SITE_INVALID,
        "limit_reached" => SITE_LIMIT,
        "not_found" => SITE_NOT_FOUND,
        "bad_request" => SITE_BAD_REQUEST,
        _ => return e,
    };
    e.message = fixed.to_string();
    e
}

/// A domain as sent to the engine: not empty, at most 253 bytes (the longest name), no control
/// characters or spaces. Everything else (labels, IP addresses, URLs) is the engine's 422.
fn site_domain(domain: &str) -> Result<&str, ApiError> {
    if domain.is_empty() || domain.len() > 253 || domain.chars().any(|c| c.is_control() || c.is_whitespace()) {
        return Err(ApiError::new("invalid_input", SITE_INVALID));
    }
    Ok(domain)
}

/// Percent-encodes everything but unreserved characters, so a name can only ever be one path segment.
fn path_segment(s: &str) -> String {
    let mut out = String::with_capacity(s.len());
    for b in s.bytes() {
        if b.is_ascii_alphanumeric() || matches!(b, b'-' | b'.' | b'_' | b'~') {
            out.push(b as char);
        } else {
            out.push_str(&format!("%{b:02X}"));
        }
    }
    out
}

/// Subscription ids look like server ids.
fn subscription_id(id: &str) -> Result<&str, ApiError> {
    server_id(id).map_err(|_| ApiError::new("not_found", SUB_NOT_FOUND))
}

/// Ids are 16 lowercase hex characters; anything else cannot exist (404 on the engine too), and
/// must not be put into a path.
fn server_id(id: &str) -> Result<&str, ApiError> {
    if id.len() == 16 && id.bytes().all(|b| b.is_ascii_digit() || (b'a'..=b'f').contains(&b)) {
        Ok(id)
    } else {
        Err(ApiError::new("not_found", "Not found."))
    }
}

#[cfg(test)]
mod tests {
    use super::*;
    use crate::testutil::{testdata, FakeServer};

    const TOKEN: &str = "client-token-client-token-client-token-01";

    async fn setup() -> (FakeServer, Api) {
        let srv = FakeServer::start(TOKEN).await;
        let api = Api::new(Client::new(srv.addr, TOKEN).unwrap());
        (srv, api)
    }

    #[tokio::test]
    async fn state_is_passed_through_from_the_golden_file() {
        let (srv, api) = setup().await;
        for name in ["state_connected", "state_disconnected", "state_error_crashed", "state_error_connect_failed"] {
            let body = testdata(&format!("{name}.golden.json"));
            srv.reply("GET", "/api/v1/state", 200, &body);
            let got = api.state().await.unwrap();
            assert_eq!(got, serde_json::from_str::<Value>(&body).unwrap(), "{name}");
        }
    }

    #[tokio::test]
    async fn the_additive_tunnel_and_degraded_fields_pass_through() {
        let (srv, api) = setup().await;
        let body = testdata("state_degraded.golden.json");
        srv.reply("GET", "/api/v1/state", 200, &body);
        let got = api.state().await.unwrap();
        assert_eq!(got["snapshot"]["Tunnel"], "none");
        assert_eq!(got, serde_json::from_str::<Value>(&body).unwrap());
        // The connected-with-a-server golden says "ready" and an older engine has no field at all: both pass through unchanged.
        srv.reply("GET", "/api/v1/state", 200, &testdata("state_connected.golden.json"));
        assert_eq!(api.state().await.unwrap()["snapshot"]["Tunnel"], "ready");

        let body = testdata("routes_degraded.golden.json");
        srv.reply("GET", "/api/v1/routes", 200, &body);
        let rows = api.routes().await.unwrap();
        let flagged: Vec<&str> = rows.as_array().unwrap().iter().filter(|r| r["degraded"] == true).map(|r| r["domain"].as_str().unwrap()).collect();
        assert_eq!(flagged, ["vpn-only.example"]);
        assert_eq!(rows, serde_json::from_str::<Value>(&body).unwrap());
    }

    #[tokio::test]
    async fn the_additive_problems_list_passes_through_unchanged() {
        let (srv, api) = setup().await;
        let body = testdata("state_problems.golden.json");
        srv.reply("GET", "/api/v1/state", 200, &body);
        let got = api.state().await.unwrap();
        assert_eq!(got, serde_json::from_str::<Value>(&body).unwrap());
        let problems = got["snapshot"]["Problems"].as_array().unwrap();
        assert_eq!(problems.len(), 2);
        assert_eq!(problems[0]["Code"], "desync_failed");
        assert!(problems[0]["Detail"].as_str().unwrap().contains("exit status 87"));
        assert_eq!(problems[1]["Code"], "tunnel_engine_failed");
        // The connection stays up while a problem exists.
        assert_eq!(got["state"], "connected");
        // Other goldens carry an empty list, which also passes through.
        srv.reply("GET", "/api/v1/state", 200, &testdata("state_connected.golden.json"));
        assert_eq!(api.state().await.unwrap()["snapshot"]["Problems"], serde_json::json!([]));
    }

    #[tokio::test]
    async fn get_endpoints_parse_their_golden_files() {
        let (srv, api) = setup().await;
        srv.reply("GET", "/api/v1/routes", 200, &testdata("routes_filled.golden.json"));
        assert!(api.routes().await.unwrap().as_array().unwrap().len() > 1);
        srv.reply("GET", "/api/v1/processes", 200, &testdata("processes.golden.json"));
        assert_eq!(api.processes().await.unwrap().as_array().unwrap().len(), 3);
        srv.reply("GET", "/api/v1/version", 200, &testdata("version.golden.json"));
        let v = api.version().await.unwrap();
        assert_eq!(v.api, "v1");
        assert!(v.splitter.starts_with("splitter"));
        for name in ["splitter", "sing-box", "desync"] {
            srv.reply("GET", "/api/v1/logs", 200, &testdata(&format!("logs_{name}.golden.json")));
            let l = api.logs(name).await.unwrap();
            assert_eq!(l.name, name);
            assert!(!l.lines.is_empty());
        }
        assert!(srv.requests().iter().any(|r| r.path == "/api/v1/logs"));
    }

    #[tokio::test]
    async fn log_names_are_validated_before_any_request() {
        let (srv, api) = setup().await;
        let e = api.logs("../etc/passwd").await.unwrap_err();
        assert_eq!(e.code, "bad_request");
        assert!(srv.requests().is_empty());
    }

    #[tokio::test]
    async fn actions_send_the_right_requests() {
        let (srv, api) = setup().await;
        srv.reply("POST", "/api/v1/connect", 202, r#"{"ok":true,"state":"connecting"}"#);
        srv.reply("POST", "/api/v1/disconnect", 202, r#"{"ok":true,"state":"disconnecting"}"#);
        srv.reply("POST", "/api/v1/check-now", 202, r#"{"ok":true,"checking":true}"#);
        srv.reply("POST", "/api/v1/shutdown", 200, r#"{"ok":true}"#);
        assert_eq!(api.connect().await.unwrap().state.as_deref(), Some("connecting"));
        assert_eq!(api.disconnect().await.unwrap().state.as_deref(), Some("disconnecting"));
        assert_eq!(api.check_now(None).await.unwrap().checking, Some(true));
        api.check_now(Some(vec!["a.example".into()])).await.unwrap();
        assert!(api.shutdown().await.unwrap().ok);
        let reqs = srv.requests();
        assert_eq!(reqs[2].body, b"{}");
        assert_eq!(reqs[3].body, br#"{"domains":["a.example"]}"#);
    }

    #[tokio::test]
    async fn server_management_round_trip() {
        let (srv, api) = setup().await;
        srv.reply("GET", "/api/v1/servers", 200, &testdata("servers_filled.golden.json"));
        let list = api.servers().await.unwrap();
        assert!(list.iter().any(|s| s.active));
        srv.reply("GET", "/api/v1/servers", 200, &testdata("servers_empty.golden.json"));
        assert!(api.servers().await.unwrap().is_empty());

        srv.reply("POST", "/api/v1/servers", 201, &testdata("server_created.golden.json"));
        let s = api.add_server("vless://pasted-secret-link", Some("Mine")).await.unwrap();
        assert_eq!(s.id, "0000000000000001");
        api.add_server("vless://pasted-secret-link", Some("")).await.unwrap();
        let reqs = srv.requests();
        let last = reqs.len();
        assert_eq!(reqs[last - 2].body, br#"{"input":"vless://pasted-secret-link","name":"Mine"}"#);
        assert_eq!(reqs[last - 1].body, br#"{"input":"vless://pasted-secret-link"}"#);

        srv.reply("POST", "/api/v1/servers/0000000000000001/activate", 200, &testdata("server_activate_disconnected.golden.json"));
        assert!(!api.activate_server("0000000000000001").await.unwrap().reloaded);
        srv.reply("POST", "/api/v1/servers/0000000000000001/activate", 202, &testdata("server_activate_connected.golden.json"));
        assert!(api.activate_server("0000000000000001").await.unwrap().reloaded);
        srv.reply("DELETE", "/api/v1/servers/0000000000000001", 200, &testdata("server_deleted.golden.json"));
        assert!(api.delete_server("0000000000000001").await.unwrap().ok);

        srv.reply("POST", "/api/v1/servers/test", 200, &testdata("server_test_ok.golden.json"));
        let t = api.test_server(&TestRequest { id: None, input: Some("x".into()) }).await.unwrap();
        assert!(t.ok);
        srv.reply("POST", "/api/v1/servers/test", 200, &testdata("server_test_unsupported_protocol.golden.json"));
        let t = api.test_server(&TestRequest { id: Some("0000000000000001".into()), input: None }).await.unwrap();
        assert_eq!(t.code, "unsupported_protocol");
    }

    #[tokio::test]
    async fn bad_server_ids_and_test_requests_never_reach_the_engine() {
        let (srv, api) = setup().await;
        for bad in ["", "../x", "0000000000000001/../../x", "ABCDEF0123456789", "000000000000000g"] {
            assert_eq!(api.activate_server(bad).await.unwrap_err().code, "not_found", "{bad}");
            assert_eq!(api.delete_server(bad).await.unwrap_err().code, "not_found", "{bad}");
        }
        let both = TestRequest { id: Some("a".into()), input: Some("b".into()) };
        let none = TestRequest { id: None, input: None };
        assert_eq!(api.test_server(&both).await.unwrap_err().code, "bad_request");
        assert_eq!(api.test_server(&none).await.unwrap_err().code, "bad_request");
        assert!(srv.requests().is_empty());
    }

    #[tokio::test]
    async fn every_golden_error_body_maps_to_code_message_and_commands() {
        let (srv, api) = setup().await;
        let dir = std::path::Path::new(env!("CARGO_MANIFEST_DIR")).join("../../api/desktop/testdata");
        let mut seen = 0;
        for entry in std::fs::read_dir(dir).unwrap() {
            let name = entry.unwrap().file_name().to_string_lossy().into_owned();
            if !name.starts_with("error_") || !name.ends_with(".golden.json") {
                continue;
            }
            let body = testdata(&name);
            let want: Value = serde_json::from_str(&body).unwrap();
            let status = match want["code"].as_str().unwrap() {
                "bad_request" => 400,
                "forbidden" => 403,
                "not_found" | "unknown_domain" => 404,
                "method_not_allowed" => 405,
                "busy" => 409,
                "too_large" => 413,
                "invalid_input" | "unsupported_protocol" | "subscription_encrypted" => 422,
                "duplicate" | "limit_reached" | "subscription_managed" => 409,
                "engine_unreachable" => 503,
                _ => 500,
            };
            srv.reply("GET", "/api/v1/state", status, &body);
            let e = api.state().await.unwrap_err();
            assert_eq!(e.code, want["code"].as_str().unwrap(), "{name}");
            assert_eq!(e.message, want["error"].as_str().unwrap(), "{name}");
            seen += 1;
        }
        assert!(seen >= 15, "found only {seen} golden error files");
    }

    #[tokio::test]
    async fn needs_setup_error_keeps_its_commands() {
        let (srv, api) = setup().await;
        let body =
            r#"{"error":"One-time setup is needed on this computer.","code":"needs_setup","commands":["nft add table inet splitter"]}"#;
        srv.reply("POST", "/api/v1/connect", 409, body);
        let e = api.connect().await.unwrap_err();
        assert_eq!(e.code, "needs_setup");
        assert_eq!(e.commands.as_deref(), Some(&["nft add table inet splitter".to_string()][..]));
    }

    #[tokio::test]
    async fn status_only_errors_without_a_json_body_are_mapped_by_status() {
        let (srv, api) = setup().await;
        srv.reply("GET", "/api/v1/state", 503, "");
        assert_eq!(api.state().await.unwrap_err().code, "engine_unreachable");
        srv.reply("GET", "/api/v1/state", 500, "<html>");
        assert_eq!(api.state().await.unwrap_err().code, "internal");
    }

    #[tokio::test]
    async fn a_401_means_the_engine_is_not_ours_and_leaks_nothing() {
        let srv = FakeServer::start(TOKEN).await;
        let wrong = "wrong-token-wrong-token-wrong-token-0001";
        let api = Api::new(Client::new(srv.addr, wrong).unwrap());
        let e = api.state().await.unwrap_err();
        assert!(e.is_engine_lost());
        let shown = format!("{e} {e:?} {}", serde_json::to_string(&e).unwrap());
        assert!(!shown.contains(wrong) && !shown.contains(TOKEN));
        assert!(!format!("{api:?}").contains(wrong));
    }

    #[tokio::test]
    async fn pasted_input_never_appears_in_errors() {
        let (srv, api) = setup().await;
        srv.reply("POST", "/api/v1/servers", 422, &testdata("error_server_invalid.golden.json"));
        let marker = "vless://MARKER-SECRET-1234@example.com:443";
        let e = api.add_server(marker, None).await.unwrap_err();
        assert_eq!(e.code, "invalid_input");
        assert!(!format!("{e:?}").contains("MARKER-SECRET"));
    }

    #[tokio::test]
    async fn malformed_success_bodies_are_rejected_not_forwarded() {
        let (srv, api) = setup().await;
        srv.reply("GET", "/api/v1/version", 200, r#"{"unexpected":true}"#);
        assert_eq!(api.version().await.unwrap_err().code, "engine_unreachable");
        srv.reply("GET", "/api/v1/state", 200, "not json");
        assert!(api.state().await.is_err());
    }

    #[tokio::test]
    async fn site_rules_round_trip() {
        let (srv, api) = setup().await;
        srv.reply("GET", "/api/v1/sites", 200, &testdata("sites_filled.golden.json"));
        let list = api.sites().await.unwrap();
        assert_eq!(list.len(), 2);
        assert_eq!(list[1].action, "block");
        srv.reply("GET", "/api/v1/sites", 200, &testdata("sites_empty.golden.json"));
        assert!(api.sites().await.unwrap().is_empty());

        srv.reply("POST", "/api/v1/sites", 201, &testdata("site_created.golden.json"));
        let r = api.set_site("example.com", "tunnel").await.unwrap();
        assert_eq!((r.domain.as_str(), r.action.as_str()), ("example.com", "tunnel"));
        srv.reply("POST", "/api/v1/sites", 200, &testdata("site_updated.golden.json"));
        assert_eq!(api.set_site("example.com", "direct").await.unwrap().action, "direct");
        srv.reply("DELETE", "/api/v1/sites/example.com", 200, &testdata("site_deleted.golden.json"));
        assert!(api.delete_site("example.com").await.unwrap().ok);

        let reqs = srv.requests();
        let posts: Vec<_> = reqs.iter().filter(|r| r.method == "POST").collect();
        let sent: Value = serde_json::from_slice(&posts[0].body).unwrap();
        assert_eq!(sent, json!({ "domain": "example.com", "action": "tunnel" }));
        assert_eq!(reqs.last().unwrap().path, "/api/v1/sites/example.com");
        assert!(reqs.last().unwrap().body.is_empty());
    }

    #[tokio::test]
    async fn site_errors_map_to_fixed_sentences() {
        let (srv, api) = setup().await;
        let cases = [
            ("POST", "/api/v1/sites", 422, "error_site_invalid_domain.golden.json", "invalid_input"),
            ("POST", "/api/v1/sites", 409, "error_site_limit.golden.json", "limit_reached"),
            ("DELETE", "/api/v1/sites/my-site.test", 404, "error_site_not_found.golden.json", "not_found"),
            ("POST", "/api/v1/sites", 400, "error_site_domain_missing.golden.json", "bad_request"),
        ];
        for (method, path, status, golden, code) in cases {
            srv.reply(method, path, status, &testdata(golden));
            let e = if method == "POST" {
                api.set_site("my-site.test", "block").await.unwrap_err()
            } else {
                api.delete_site("my-site.test").await.unwrap_err()
            };
            assert_eq!(e.code, code, "{golden}");
            assert!(!e.message.contains("my-site"), "{golden}");
        }
        // A hostile engine body cannot put its own text (or the typed name) into the message.
        srv.reply("POST", "/api/v1/sites", 422, r#"{"error":"bad: secret-site.example","code":"invalid_input"}"#);
        let e = api.set_site("secret-site.example", "block").await.unwrap_err();
        assert!(!format!("{e:?}").contains("secret-site"));
        // Other codes keep the engine's sentence; a lost engine stays recognisable.
        srv.reply("POST", "/api/v1/sites", 500, &testdata("error_site_internal.golden.json"));
        assert_eq!(api.set_site("example.com", "block").await.unwrap_err().code, "internal");
        srv.reply("POST", "/api/v1/sites", 503, "");
        assert!(api.set_site("example.com", "block").await.unwrap_err().is_engine_lost());
    }

    #[tokio::test]
    async fn bad_site_arguments_never_reach_the_engine() {
        let (srv, api) = setup().await;
        let long = "a".repeat(254);
        for bad in ["", "a b.example", "x\n.example", long.as_str()] {
            assert_eq!(api.set_site(bad, "block").await.unwrap_err().code, "invalid_input");
            assert_eq!(api.delete_site(bad).await.unwrap_err().code, "invalid_input");
        }
        for bad in ["", "none", "proxy", "BLOCK"] {
            assert_eq!(api.set_site("example.com", bad).await.unwrap_err().code, "bad_request", "{bad}");
        }
        assert!(srv.requests().is_empty());
    }

    #[test]
    fn site_names_stay_one_path_segment() {
        assert_eq!(path_segment("example.com"), "example.com");
        assert_eq!(path_segment("a/b?c#d"), "a%2Fb%3Fc%23d");
        assert_eq!(path_segment("../x"), "..%2Fx");
        assert_eq!(path_segment("\u{43f}"), "%D0%BF");
    }

    #[tokio::test]
    async fn site_calls_do_not_leak_the_token() {
        let (srv, api) = setup().await;
        srv.reply("POST", "/api/v1/sites", 422, &testdata("error_site_invalid_domain.golden.json"));
        let e = api.set_site("example.com", "block").await.unwrap_err();
        let shown = format!("{e} {e:?} {}", serde_json::to_string(&e).unwrap());
        assert!(!shown.contains(TOKEN));
    }

    #[tokio::test]
    async fn desync_endpoints_parse_their_golden_files() {
        let (srv, api) = setup().await;
        srv.reply("GET", "/api/v1/desync", 200, &testdata("desync_preset.golden.json"));
        let d = api.desync().await.unwrap();
        assert_eq!((d.mode.as_str(), d.preset.as_str(), d.searching), ("preset", "alt2-multisplit", false));
        assert!(d.last_search.is_none());
        srv.reply("GET", "/api/v1/desync", 200, &testdata("desync_auto_searching.golden.json"));
        let d = api.desync().await.unwrap();
        assert!(d.searching);
        let l = d.last_search.unwrap();
        assert_eq!((l.chosen.as_str(), l.outcome.as_str(), l.tried.len()), ("alt3-hostfakesplit", "chosen", 2));
        assert_eq!((l.tried[1].fixed, l.tried[1].total), (3, 3));
        srv.reply("GET", "/api/v1/desync/presets", 200, &testdata("desync_presets.golden.json"));
        let ps = api.desync_presets().await.unwrap();
        assert_eq!(ps[0].id, "alt2-multisplit");
        assert!(!ps[0].description.is_empty());
    }

    #[tokio::test]
    async fn set_desync_sends_the_preset_and_validates_it_first() {
        let (srv, api) = setup().await;
        srv.reply("POST", "/api/v1/desync", 200, &testdata("desync_set_preset.golden.json"));
        let d = api.set_desync("alt3-hostfakesplit").await.unwrap();
        assert_eq!(d.preset, "alt3-hostfakesplit");
        let sent = srv.requests().last().unwrap().clone();
        assert_eq!(sent.path, "/api/v1/desync");
        assert!(String::from_utf8_lossy(&sent.body).contains(r#""preset":"alt3-hostfakesplit""#));
        let before = srv.requests().len();
        for bad in ["", "../x", "ALT2", "a b", &"x".repeat(65)] {
            assert_eq!(api.set_desync(bad).await.unwrap_err().code, "invalid_input", "{bad}");
        }
        assert_eq!(srv.requests().len(), before);
    }

    #[tokio::test]
    async fn desync_errors_map_to_their_codes() {
        let (srv, api) = setup().await;
        let cases = [
            ("/api/v1/desync", 422, "error_desync_invalid_preset.golden.json", "invalid_input"),
            ("/api/v1/desync", 422, "error_desync_program_missing.golden.json", "program_missing"),
            ("/api/v1/desync/search", 409, "error_desync_search_busy.golden.json", "busy"),
            ("/api/v1/desync/search", 409, "error_desync_not_auto.golden.json", "not_auto"),
            ("/api/v1/desync/search", 409, "error_desync_no_domains.golden.json", "no_domains"),
        ];
        for (path, status, file, code) in cases {
            srv.reply("POST", path, status, &testdata(file));
            let e = if path.ends_with("search") { api.start_desync_search().await.unwrap_err() } else { api.set_desync("alt2-multisplit").await.unwrap_err() };
            assert_eq!(e.code, code, "{file}");
        }
        srv.reply("POST", "/api/v1/desync", 422, r#"{"error":"bad: secret","code":"invalid_input"}"#);
        let e = api.set_desync("alt2-multisplit").await.unwrap_err();
        assert_eq!(e.message, DESYNC_INVALID);
        srv.reply("POST", "/api/v1/desync/search", 202, &testdata("desync_search_started.golden.json"));
        let r = api.start_desync_search().await.unwrap();
        assert!(r.ok && r.searching);
    }

    const SUB_ID: &str = "00000000000000a1";

    #[tokio::test]
    async fn subscriptions_parse_their_golden_files() {
        let (srv, api) = setup().await;
        srv.reply("GET", "/api/v1/subscriptions", 200, &testdata("subscriptions_empty.golden.json"));
        assert!(api.subscriptions().await.unwrap().is_empty());
        srv.reply("GET", "/api/v1/subscriptions", 200, &testdata("subscriptions_filled.golden.json"));
        let list = api.subscriptions().await.unwrap();
        assert!(list.len() >= 2);
        assert_eq!(list[0].usage.as_ref().unwrap().total, 107374182400);
        assert_eq!(list[0].counts.skipped_unsupported, 2);
        assert!(list.iter().any(|s| !s.last_error.is_empty()), "a failed one is in the golden list");
        srv.reply("POST", "/api/v1/subscriptions", 202, &testdata("subscription_created.golden.json"));
        let s = api.add_subscription("https://sub.example.com/token", None, Some(true)).await.unwrap();
        assert_eq!(s.state, "updating");
        assert!(s.usage.is_none(), "no subscription-userinfo means null usage");
        srv.reply("PATCH", &format!("/api/v1/subscriptions/{SUB_ID}"), 200, &testdata("subscription_updated.golden.json"));
        let s = api.edit_subscription(SUB_ID, Some("Work"), Some(false)).await.unwrap();
        assert_eq!((s.name.as_str(), s.auto_update), ("Work", false));
        srv.reply("POST", &format!("/api/v1/subscriptions/{SUB_ID}/refresh"), 202, &testdata("subscription_refresh.golden.json"));
        assert_eq!(api.refresh_subscription(SUB_ID).await.unwrap().state, "updating");
        srv.reply("DELETE", &format!("/api/v1/subscriptions/{SUB_ID}"), 200, &testdata("subscription_deleted.golden.json"));
        assert!(api.delete_subscription(SUB_ID).await.unwrap().ok);
    }

    #[tokio::test]
    async fn subscription_requests_carry_only_what_was_given() {
        let (srv, api) = setup().await;
        srv.reply("POST", "/api/v1/subscriptions", 202, &testdata("subscription_created.golden.json"));
        api.add_subscription("https://sub.example.com/t", Some("Mine"), Some(false)).await.unwrap();
        api.add_subscription("https://sub.example.com/t", Some(""), None).await.unwrap();
        srv.reply("PATCH", &format!("/api/v1/subscriptions/{SUB_ID}"), 200, &testdata("subscription_updated.golden.json"));
        api.edit_subscription(SUB_ID, Some(""), None).await.unwrap();
        api.edit_subscription(SUB_ID, None, Some(true)).await.unwrap();
        let reqs = srv.requests();
        let body = |i: usize| serde_json::from_slice::<Value>(&reqs[i].body).unwrap();
        assert_eq!(body(0), json!({ "url": "https://sub.example.com/t", "name": "Mine", "autoUpdate": false }));
        assert_eq!(body(1), json!({ "url": "https://sub.example.com/t" }));
        assert_eq!(body(2), json!({ "name": "" }), "an empty name restores the provider's title");
        assert_eq!(body(3), json!({ "autoUpdate": true }));
    }

    #[tokio::test]
    async fn bad_subscription_requests_never_reach_the_engine() {
        let (srv, api) = setup().await;
        for bad in ["", "../x", "0000000000000001/../../x", "ABCDEF0123456789"] {
            assert_eq!(api.refresh_subscription(bad).await.unwrap_err().code, "not_found", "{bad}");
            assert_eq!(api.delete_subscription(bad).await.unwrap_err().code, "not_found", "{bad}");
            assert_eq!(api.edit_subscription(bad, Some("x"), None).await.unwrap_err().code, "not_found", "{bad}");
        }
        assert_eq!(api.edit_subscription(SUB_ID, None, None).await.unwrap_err().code, "bad_request");
        assert_eq!(api.add_subscription("   ", None, None).await.unwrap_err().code, "bad_request");
        assert!(srv.requests().is_empty());
    }

    #[tokio::test]
    async fn subscription_errors_map_to_their_codes_with_fixed_sentences() {
        let (srv, api) = setup().await;
        let add = [
            (422, "error_subscription_invalid.golden.json", "invalid_input", SUB_INVALID),
            (422, "error_subscription_url_too_long.golden.json", "invalid_input", SUB_TOO_LONG),
            (422, "error_subscription_encrypted.golden.json", "subscription_encrypted", SUB_ENCRYPTED),
            (409, "error_subscription_duplicate.golden.json", "duplicate", SUB_DUPLICATE),
            (409, "error_subscription_limit.golden.json", "limit_reached", SUB_LIMIT),
            (400, "error_subscription_bad_request.golden.json", "bad_request", SUB_BAD_REQUEST),
            (413, "error_subscription_too_large.golden.json", "too_large", SUB_TOO_LARGE),
            (500, "error_subscription_internal.golden.json", "internal", "Something went wrong."),
        ];
        for (status, file, code, sentence) in add {
            srv.reply("POST", "/api/v1/subscriptions", status, &testdata(file));
            let e = api.add_subscription("https://sub.example.com/t", None, None).await.unwrap_err();
            assert_eq!((e.code.as_str(), e.message.as_str()), (code, sentence), "{file}");
        }
        let others = [
            ("POST", format!("/api/v1/subscriptions/{SUB_ID}/refresh"), 409, "error_subscription_busy.golden.json", "busy"),
            ("POST", format!("/api/v1/subscriptions/{SUB_ID}/refresh"), 404, "error_subscription_not_found.golden.json", "not_found"),
            ("DELETE", format!("/api/v1/subscriptions/{SUB_ID}"), 409, "error_subscription_delete_busy.golden.json", "busy"),
        ];
        for (method, path, status, file, code) in others {
            srv.reply(method, &path, status, &testdata(file));
            let e = if method == "DELETE" { api.delete_subscription(SUB_ID).await.unwrap_err() } else { api.refresh_subscription(SUB_ID).await.unwrap_err() };
            assert_eq!(e.code, code, "{file}");
            assert!(!e.message.is_empty());
        }
        srv.reply("PATCH", &format!("/api/v1/subscriptions/{SUB_ID}"), 400, &testdata("error_subscription_patch_empty.golden.json"));
        assert_eq!(api.edit_subscription(SUB_ID, Some("x"), None).await.unwrap_err().code, "bad_request");
    }

    #[tokio::test]
    async fn server_calls_keep_the_subscription_codes() {
        let (srv, api) = setup().await;
        srv.reply("POST", "/api/v1/servers", 422, &testdata("error_server_subscription_encrypted.golden.json"));
        assert_eq!(api.add_server("happ://crypt3/x", None).await.unwrap_err().code, "subscription_encrypted");
        srv.reply("DELETE", "/api/v1/servers/0000000000000002", 409, &testdata("error_server_subscription_managed.golden.json"));
        assert_eq!(api.delete_server("0000000000000002").await.unwrap_err().code, "subscription_managed");
        srv.reply("POST", "/api/v1/servers/test", 200, &testdata("server_test_subscription_encrypted.golden.json"));
        let t = api.test_server(&TestRequest { id: None, input: Some("happ://crypt3/x".into()) }).await.unwrap();
        assert_eq!((t.ok, t.code.as_str()), (false, "subscription_encrypted"));
        srv.reply("GET", "/api/v1/servers", 200, &testdata("servers_subscription.golden.json"));
        let list = api.servers().await.unwrap();
        assert_eq!(list[0].subscription_id, "");
        assert!(list[1].stale && list[1].active && list[1].subscription_id == SUB_ID);
        srv.reply("GET", "/api/v1/servers", 200, &testdata("servers_filled.golden.json"));
        assert!(api.servers().await.unwrap().iter().all(|s| s.subscription_id.is_empty() && !s.stale), "an older engine answer reads as manual");
    }

    /// The URL is a secret: an engine (or a tampered one) that quotes it in an error, or a malformed
    /// answer, must not get it into anything the webview or a log sees.
    #[tokio::test]
    async fn the_subscription_url_never_reaches_an_error_or_a_debug_dump() {
        let (srv, api) = setup().await;
        let marker = "https://sub.example.com/MARKER-TOKEN-9f3a";
        let quoting = format!(r#"{{"error":"bad url {marker}","code":"invalid_input","commands":["{marker}"]}}"#);
        for (status, body) in [(422, quoting.clone()), (409, quoting.replace("invalid_input", "duplicate")), (500, quoting.replace("invalid_input", "odd_new_code"))] {
            srv.reply("POST", "/api/v1/subscriptions", status, &body);
            let e = api.add_subscription(marker, Some("n"), Some(true)).await.unwrap_err();
            let shown = format!("{e} {e:?} {}", serde_json::to_string(&e).unwrap());
            assert!(!shown.contains("MARKER-TOKEN"), "{shown}");
        }
        // A success answer that is not a subscription is rejected without echoing anything.
        srv.reply("POST", "/api/v1/subscriptions", 202, &format!(r#"{{"url":"{marker}"}}"#));
        let e = api.add_subscription(marker, None, None).await.unwrap_err();
        assert!(!format!("{e} {e:?}").contains("MARKER-TOKEN"));
        assert!(!format!("{api:?}").contains("MARKER-TOKEN"));
        // The success path returns nothing of the request either.
        srv.reply("POST", "/api/v1/subscriptions", 202, &testdata("subscription_created.golden.json"));
        let s = api.add_subscription(marker, None, None).await.unwrap();
        assert!(!format!("{s:?} {}", serde_json::to_string(&s).unwrap()).contains("MARKER-TOKEN"));
    }
}
