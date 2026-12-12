// Obhod user-facing copy from the clickable MVP (deleted in Stage B, 2026-11-01), as typed data.
// English only today; keep keys stable so these become the i18n source (e.g. vue-i18n).
// Rule: no network words on main surfaces. Engine names (direct, tunnel, ...) appear only in Details.

import type { Route } from './tokens';

export type EngineState = 'disconnected' | 'connecting' | 'connected' | 'disconnecting';

/** User words for engine routes (docs/UI.md §2). Order: main paths, then extras shown only when non-empty. */
export const routes: Record<Route, { word: string; long: string; line: string }> = {
  direct: { word: 'Everyday', long: 'Everyday sites', line: 'Straight through, full speed' },
  tunnel: { word: 'Blocked', long: 'Blocked sites', line: 'A safe detour, only when needed' },
  desync: { word: 'Picky', long: 'Picky sites', line: 'A quiet fix, right on your device' },
  proxy: { word: 'Via proxy', long: 'Via proxy', line: 'Through your extra proxy' },
  block: { word: 'Blocked by you', long: 'Blocked by you', line: 'Never opened' },
};
export const mainRoutes: Route[] = ['direct', 'tunnel', 'desync'];
export const extraRoutes: Route[] = ['proxy', 'block'];

/**
 * Big button per state (docs/UI.md §4). `name` is the accessible name (state included).
 * `look` maps to the button styles in README.md "Big button". {savings} is a percentage like "78%".
 */
export const bigButton = {
  disconnected: { look: 'idle', label: 'Start', name: 'Start, currently off', sub: 'Off. Your traffic goes as usual.' },
  connecting: { look: 'busy', label: 'Starting…', name: 'Starting, please wait', sub: 'Asking for permission and starting.' },
  connected: { look: 'on', label: 'Stop', name: 'Stop, currently on', sub: 'On. {savings} of your traffic stays off the detour.' },
  disconnecting: { look: 'busy-dim', label: 'Stopping…', name: 'Stopping, please wait', sub: '' },
  error: { look: 'idle', label: 'Try again', name: 'Try again, currently off: {sentence}', sub: '{sentence}' },
  noEngine: { look: 'off', label: '–', name: 'Start, unavailable: the engine is not running', sub: 'The engine is not running.' },
} as const;

/** Suggested action kinds for errors; each error has exactly one. */
export type ErrorAction = 'retry' | 'setup' | 'none' | 'restart-engine' | 'detour' | 'log';

/** Error codes from the control API → sentence and the one suggested action (docs/UI.md §10). */
export const errors: Record<string, { sentence: string; action: ErrorAction }> = {
  permission_denied: { sentence: 'Permission was not given.', action: 'retry' },
  needs_admin: { sentence: 'The app needs permission to change how traffic is routed.', action: 'retry' },
  needs_setup: { sentence: 'One-time setup is needed on this computer.', action: 'setup' },
  already_running: { sentence: 'Obhod is already running.', action: 'none' },
  port_busy: { sentence: "Another program is using the app's port.", action: 'restart-engine' },
  tunnel_missing: { sentence: 'The detour server is not set up or cannot be reached.', action: 'detour' },
  program_missing: { sentence: 'A required program is missing next to the app. Reinstall the app.', action: 'log' },
  connect_failed: { sentence: 'Could not connect. See the engine log for details.', action: 'log' },
  crashed: { sentence: 'The connection stopped unexpectedly.', action: 'log' },
  engine_unreachable: { sentence: 'The engine is not running.', action: 'restart-engine' },
};
export const unknownError = 'Something went wrong.';

/** connect_failed that arrives while the state is `connected` means a server switch that could not be applied. */
export const switchFailed = 'The new server could not be used. The previous server is still in place.';

/**
 * Failed server calls (docs/UI.md §10). invalid_input and unsupported_protocol show the engine's own fixed sentence
 * (never a value from the input); the others are the UI's.
 */
export const serverErrors = {
  duplicate: 'This server is already in the list.',
  limit_reached: 'The list is full (20 servers). Remove one first.',
  too_large: 'The link or JSON is too large.',
  not_found: 'This server is no longer in the list.',
  busy: 'The engine is busy connecting or disconnecting. Try again in a moment.',
  busyRemove: 'This server cannot be removed now. Stop the app first, or wait until it has finished starting or stopping.',
  badName: 'The name must be 1 to 60 characters.',
  invalidFallback: 'The link or JSON is not valid.',
  unsupportedFallback: 'This kind of server is not supported.',
  /** DELETE /servers/{id} on a subscription's server (docs/UI.md §10). */
  subscription_managed: 'This server comes from a subscription. Remove the subscription instead.',
} as const;

/** The pasted text is an encrypted Happ link (`subscription_encrypted`, docs/UI.md §10). Nothing is stored. */
export const subscriptionEncrypted = 'This is an encrypted Happ link. Ask your provider for the plain subscription URL.';

/**
 * Failed subscription calls (docs/UI.md §10). Fixed sentences: the app never shows the engine's text for these and
 * never a value from the pasted address.
 */
export const subscriptionErrors = {
  invalid_input: "Use the subscription's https:// address, without a user name or password.",
  tooLong: 'The subscription URL is too long.',
  subscription_encrypted: subscriptionEncrypted,
  duplicate: 'This subscription is already in the list.',
  limit_reached: 'You can add up to 5 subscriptions. Remove one first.',
  busy: 'This subscription is already updating.',
  busyRemove: 'This subscription cannot be removed now. Stop the app first (Stop on Home), or wait until it has finished starting or stopping.',
  busyAny: 'The engine is busy connecting or disconnecting. Try again in a moment.',
  not_found: 'This subscription is no longer in the list.',
  too_large: 'The pasted text is too large.',
  badName: 'The name must be 1 to 60 characters.',
  badRequest: 'The engine did not accept this request.',
  pasteFirst: 'Paste the subscription address from your provider first.',
  generic: 'Something went wrong.',
} as const;

/**
 * `lastError` of a subscription: why the last update failed (docs/UI.md §10). The servers of a failed update are kept.
 * A code this version does not know gets `lastErrorUnknown`.
 */
export const lastErrors: Record<string, string> = {
  network: 'Could not reach your provider. Your servers were kept.',
  tls: 'Could not open a secure connection to your provider. Your servers were kept.',
  http_status: 'Your provider refused the request. The subscription may have expired. Your servers were kept.',
  too_large: 'Your provider sent more than this app accepts. Your servers were kept.',
  blocked_address: 'The subscription points to a local or private address, which the app does not allow.',
  encrypted: 'Your provider sent an encrypted list that only Happ can read. Ask for a plain subscription.',
  format: 'Your provider sent a format this app cannot read. Your servers were kept.',
  empty: 'Your provider sent an empty list. Your servers were kept.',
  no_usable: "None of your provider's servers can be used by this app. Your servers were kept.",
};
export const lastErrorUnknown = 'The last update failed. Your servers were kept.';

export const actions = {
  restartEngine: 'Restart engine',
  showLog: 'Show engine log',
  showSetup: 'Show setup commands',
  openDetour: 'Open Detour server settings',
  checkAll: 'Check all again',
  checkSite: 'Check this site again',
  checking: 'Checking…',
  checkingToast: 'Checking all sites again…',
  details: 'Details',
  copy: 'Copy',
  copyCommands: 'Copy commands',
  close: 'Close',
  quit: 'Quit Obhod',
  restartNow: 'Restart now',
  clearView: 'Clear view',
  addServer: 'Add server',
  addSubscription: 'Add subscription',
  makeActive: 'Make active',
  remove: 'Remove',
  cancel: 'Cancel',
  test: 'Test',
  exportDiagnostics: 'Export diagnostics…',
  openLogs: 'Open logs folder',
  checkUpdates: 'Check for updates',
  later: 'later',
  refresh: 'Refresh',
  loading: 'Loading…',
} as const;

export const pages = {
  nav: { home: 'Home', sites: 'Sites', activity: 'Activity', settings: 'Settings', help: 'Help' },
  home: {
    networkLine: 'Network: {label}',
    learning: 'Still learning this network',
    savings: '{savings} of your traffic stays off the detour',
    /** One line under the cards while some site uses the quiet fix. */
    desyncLine: {
      preset: 'Picky sites use: {name}',
      auto: 'Picky sites, automatic: {name}',
      autoSearching: 'Picky sites, automatic: searching for the best fix…',
      custom: 'Picky sites use your own setting',
      change: 'Change',
      label: 'Quiet fix for picky sites',
    },
    cardCount: { one: '{n} site', other: '{n} sites' },
    cardTraffic: '{bytes} today',
    cardNeverOpened: 'never opened',
    /** Muted line on the Blocked card while there is no detour server. */
    cardNoDetour: 'No detour server yet: these sites open directly and may not load.',
    startDetails: {
      summary: 'Details',
      hint: 'What the engine reported. It stays on this computer; copy it if you ask for help.',
      label: 'Engine details',
      copied: 'Details copied.',
      copyFailed: 'Could not copy. Select the text instead.',
    },
    /** Banners for `snapshot.Problems`: something does not work while the app is on. No network words. */
    problems: {
      desync_failed: 'The quiet fix could not start. Picky sites may not open.',
      tunnel_engine_failed: 'The detour stopped working. Blocked sites may not open.',
      /** An unknown code without a sentence of its own. */
      unknown: 'Something is not working.',
      label: 'Problems',
      summary: 'Details',
      hint: 'What the engine reported. It stays on this computer; copy it if you ask for help.',
      detailsLabel: 'Problem details',
      copied: 'Details copied.',
      copyFailed: 'Could not copy. Select the text instead.',
      /** The status line of the app shell. */
      status: { one: 'On, with a problem', other: 'On, with {n} problems' },
    },
  },
  sites: {
    title: 'Sites',
    lead: 'What the app decided for each site. It updates by itself.',
    search: 'Search sites',
    tabAll: 'All',
    columns: { site: 'Site', path: 'Path', since: 'Since', decided: 'Decided' },
    empty: 'Still learning this network. Sites will appear in a few seconds.',
    count: { one: '{n} site', other: '{n} sites' },
    countMatching: ' matching “{query}”',
    noMatch: 'No sites match “{query}”.',
    noneOnPath: 'No sites on this path yet.',
    panel: { path: 'Path', since: 'Since', decided: 'Decided', lastCheck: 'Last check (all sites)', history: 'History', alwaysUse: 'Always use…', removeRule: 'Remove my rule', ruleNote: 'You chose this path, so the app does not check this site.' },
    sources: { checked: 'Checked on this network', static: 'From a fixed list', default: 'Safe default until checked', user: 'Set by you' },
    addSite: 'Add a site',
    /** A Blocked site while there is no detour server (route `degraded`). */
    noDetour: { flag: 'No detour', note: 'There is no detour server yet, so this site opens directly and may not load. Add a server in Settings → Detour server.' },
    /** The rule dialog (Add a site, Always use…). The four choices reuse `routes` (word and line). */
    rule: {
      addTitle: 'Add a site',
      useTitle: 'Always use a path for {site}',
      siteLabel: 'Site',
      siteHelp: 'Only the name, for example example.com. A pasted address is cleaned up for you.',
      pathLabel: 'Always use this path',
      add: 'Add site',
      save: 'Save',
      saving: 'Saving…',
      added: '{site} will always use {path}.',
      changed: '{site} will now always use {path}.',
      removed: 'Your rule for {site} is gone. The app decides again.',
    },
    ruleErrors: {
      empty: 'Enter a site name, for example example.com.',
      address: 'Enter the site name, not an IP address.',
      notName: 'That is not a plain site name. Enter only the name, for example example.com.',
      limit: 'You have reached the limit of 500 rules. Remove one first.',
      notFound: 'There is no rule for this site any more.',
      rejected: 'The engine did not accept this rule.',
    },
  },
  activity: {
    title: 'Activity',
    tabs: { changes: 'Changes', traffic: 'Traffic', network: 'Network', warnings: 'Warnings' },
    changesLead: 'Route changes the app made. Click one to open that site.',
    change: '{site} moved from {from} to {to} · {time}',
    noChanges: 'No changes this session.',
    noChangesShown: 'No changes to show.',
    noNetworksYet: 'None yet.',
    trafficLead: 'Live numbers appear while the app is on. Totals below are for today.',
    networkPrivacy: 'Networks are shown by name only. The app never shows or stores your public address.',
    networksSeen: 'Networks seen this session',
    nextCheck: 'Next check',
    noWarnings: 'No warnings. Everything looks fine.',
    whatToDo: 'What to do: ',
  },
  settings: {
    title: 'Settings',
    tabs: { general: 'General', detour: 'Detour server', desync: 'Picky sites', advanced: 'Advanced', about: 'About' },
    general: {
      autostart: 'Start the app when I sign in',
      autoconnect: 'Connect automatically when the app starts',
      hideToTray: { label: 'Close button hides to tray', hint: 'Quit from the tray menu or below.' },
      notifications: { label: 'Show notifications', hint: 'Connected, stopped after an error, and when a detour is first needed on a network.' },
      language: 'Language',
    },
    detour: {
      lead: 'Needed to open Blocked sites. The link or subscription address is kept private and never shown again.',
      ready: 'Ready',
      missing: 'Missing',
      active: 'Active',
      none: 'No servers yet. Add the link your provider gave you.',
      addressHidden: 'Address hidden',
      showAddress: 'Show address',
      hideAddress: 'Hide address',
      count: '{n} of 20 servers',
      /** Shown once there is a subscription. */
      subCount: '{n} of 5 subscriptions',
      switchHint: 'Switching while On restarts the connection once, about a second.',
      busyHint: 'The app is starting or stopping. Server changes are available again in a moment.',
      switching: 'Switching to {name}. The connection restarts once.',
      nowActive: '{name} is now in use.',
      added: '{name} added. Make it active to use it.',
      removed: '{name} removed.',
      add: {
        title: 'Add a detour server',
        inputLabel: 'Server link, subscription address or JSON',
        inputHelp: 'Paste a link from your provider (vless, vmess, trojan, ss, hy2, tuic, socks), the https:// address of a subscription, or one sing-box server object in JSON. It is never shown again.',
        nameLabel: 'Name (optional)',
        nameHelp: 'Up to 60 characters. Without a name the app picks one.',
        subNameHelp: "Up to 60 characters. Without a name the app uses your provider's title.",
        /** The dialog in subscription mode (the pasted text is one https:// address). */
        subMode: 'This is a subscription. The app will add its servers and keep them up to date.',
        autoLabel: 'Update automatically',
        autoDisclosure:
          'Each update connects to your provider directly, not through the detour. Your provider sees your real address, and your internet provider can see which provider you use. Turn this off to update only when you press Refresh.',
        subAdding: 'Adding the subscription…',
        subTestHidden: 'A subscription cannot be checked before it is added.',
        pasteFirst: 'Paste the link or JSON from your provider first.',
        testing: 'Checking…',
        adding: 'Adding…',
        testOk: 'Looks fine: a {protocol} server. This check runs on this computer only; the connection itself is not tried.',
        testInvalid: 'This does not look like a valid server. Check that you pasted the whole link.',
        testUnsupported: 'This kind of server is not supported.',
      },
      remove: {
        title: 'Remove {name}?',
        body: 'It is deleted from this computer and cannot be shown again. To use it later, add the link again.',
        activeTitle: 'Stop first',
        activeBody: 'This server is in use. Stop the app first (Stop on Home), then remove it.',
      },
      /** Subscription groups in the server list (docs/UI.md §5.4). */
      sub: {
        listLabel: 'Subscriptions',
        serversCount: { one: '{n} server', other: '{n} servers' },
        expand: 'Show the servers of {name}',
        collapse: 'Hide the servers of {name}',
        updating: 'Updating…',
        refresh: 'Refresh',
        refreshLabel: 'Refresh {name}',
        rename: 'Rename',
        renameLabel: 'Rename {name}',
        remove: 'Remove subscription',
        removeLabel: 'Remove subscription {name}',
        autoLabel: 'Update automatically',
        autoOff: 'Automatic updates off',
        nextUpdate: 'Next update {when}',
        updated: 'Updated {ago}',
        updatedNever: 'Not updated yet',
        usageOf: 'Used {used} of {total}',
        usageUnlimited: 'Used {used}, no limit',
        usageNone: 'Usage not reported',
        expires: 'Expires on {date}',
        expired: 'Expired on {date}',
        noExpiry: 'No expiry date',
        lastErrorTitle: 'The last update did not work',
        noServers: 'No servers yet.',
        unknownGroup: 'Subscription',
        stale: 'No longer offered',
        staleLine: 'Your provider no longer lists this server. It stays while you use it and goes away at the next update after you switch.',
        skipped: { one: '{n} server was skipped: {parts}.', other: '{n} servers were skipped: {parts}.' },
        skipUnsupported: { one: '{n} needs a feature this app does not have yet', other: '{n} need a feature this app does not have yet' },
        skipInvalid: { one: '{n} could not be read', other: '{n} could not be read' },
        skipDuplicate: { one: '{n} was already in the list', other: '{n} were already in the list' },
        skipTruncated: { one: '{n} over the limit of 100', other: '{n} over the limit of 100' },
        addedToast: 'Adding the subscription…',
        updatedToast: '{name} updated: {servers}.',
        refreshingToast: 'Updating {name}…',
        removedToast: '{name} removed.',
        renamedToast: 'Renamed to {name}.',
        autoOnToast: 'Automatic updates are on for {name}.',
        autoOffToast: 'Automatic updates are off for {name}.',
        removeTitle: 'Remove {name}?',
        removeBody: 'Remove this subscription and its {servers}? They are deleted from this computer. To use them again, add the subscription again.',
        removeBodyNone: 'Remove this subscription? It is deleted from this computer. To use it again, add it again.',
        removeActiveTitle: 'Stop first',
        removeActiveBody: 'A server of this subscription is in use. Stop the app first (Stop on Home), then remove the subscription.',
        renameTitle: 'Rename the subscription',
        renameField: 'Name',
        renameHelp: "Up to 60 characters. Leave it empty to use your provider's title.",
        save: 'Save',
      },
      proxy: 'Extra proxy (optional)',
      proxyHint: 'Sites on the "Via proxy" path go through it. Not available yet.',
    },
    /** The Picky sites tab: which quiet fix the app uses, or let it search. Preset ids are the engine's catalogue. */
    desync: {
      lead: 'Some sites open only with a quiet fix on this computer. Pick the one that works on your network, or let the app find it.',
      loading: 'Loading the list…',
      engineDown: 'The engine is not running. The choices are available again when it is.',
      loadFailed: 'Could not read the list. Try again.',
      retry: 'Try again',
      groupLabel: 'Quiet fix',
      saving: 'Saving…',
      applied: 'Saved. The quiet fix restarts in a few seconds.',
      appliedOff: 'Saved. It applies the next time you press Start.',
      auto: {
        name: 'Automatic',
        description: 'The app tries the fixes below on your network and keeps the one that works best. It remembers the result for each network.',
      },
      custom: {
        name: 'Your own setting',
        description: 'Set in the app file by hand. Choose another entry to leave it.',
      },
      status: {
        title: 'Automatic search',
        idle: 'No search has finished yet in this session.',
        waitingStart: 'Press Start to let the app search.',
        noSites: 'No site needs the quiet fix right now, so there is nothing to search for.',
        searching: 'Searching for the best fix…',
        trying: 'Trying fix {index} of {total}: {name}',
        using: 'Using on {network}: {name}',
        usingUnknown: 'Using: {name}',
        sites: { verified: '{n} working', pending: '{n} waiting', failed: '{n} not reached' },
        lastTitle: 'Last search',
        tried: '{name}: {fixed} of {total}',
        outcome: {
          chosen: 'Found a fix that works: {name}. It reaches {fixed} of {of} sites.',
          none: 'No fix reached your picky sites on this network. They use the detour instead.',
          inconclusive: 'The search could not tell which fix is better. It tries again later.',
          error: 'The search stopped because of a problem. Try again.',
          canceled: 'The search was stopped.',
        },
      },
      searchAgain: 'Search again',
      searchAgainWhy: {
        engineDown: 'The engine is not running.',
        notConnected: 'Press Start first.',
        notAuto: 'Choose Automatic first.',
        noSites: 'No site needs the quiet fix right now.',
        searching: 'A search is running.',
      },
      searchStarted: 'Searching. This can take a few minutes.',
      errors: {
        invalid_input: 'That choice is not available.',
        program_missing: 'A required program is missing next to the app. Reinstall the app.',
        busy: 'A search is already running, or the app is not connected.',
        not_auto: 'Choose Automatic first.',
        no_domains: 'No site needs the quiet fix right now.',
        unknown: 'Something went wrong.',
      },
      /** Plain words per catalogue id; the engine's own text is the fallback for a new preset. */
      presets: {
        'alt2-multisplit': 'Cuts the first message in two and slips in a decoy. The usual first choice.',
        'alt3-hostfakesplit': 'Sends a fake greeting, then cuts the real one around a fake site name.',
        'alt-fakedsplit': 'Sends fake greetings, then cuts the real one with fakes in between.',
        'general-multisplit': 'Like the first choice, cut one byte earlier. No fake messages.',
        'alt4-fake-multisplit': 'Sends fake greetings with a shifted number, then cuts the real one in two.',
        'alt5-multidisorder': 'Cuts the first message in two and sends the pieces in reverse order.',
        'alt6-multisplit-681': 'Like the first choice, with a longer decoy in front.',
        'alt7-multisplit-sniext': 'Cuts the first message in two places, one inside the site-name field.',
        'alt8-fake-badseq': 'Sends fake greetings with a slightly shifted number before the real one.',
        'alt9-hostfakesplit-ozon': 'Cuts the real message around a fake site name that looks like a shop.',
        'alt10-fake-ts': 'Sends fake greetings with an old timestamp before the real one.',
        'alt11-fake-multisplit': 'Sends several fake greetings with an old timestamp, then cuts the real one.',
        'alt12-fake-multisplit-google': 'Same as the entry above here; it differs only for Google and YouTube in the original pack.',
        'exp-fake-multisplit': 'Experimental. Fake greetings, then a cut with a different kind of decoy.',
        'faketls-auto': 'Built-in fake greetings, then the real one cut in two and reversed.',
        'faketls-auto-alt-fakedsplit': 'Built-in fake greetings, then the real one cut with fakes in between.',
        'faketls-auto-alt2-multisplit': 'Built-in fake greetings with a far-off number, then a cut with a decoy.',
        'faketls-auto-alt3-multisplit-ts': 'Built-in fake greetings with an old timestamp, then a cut with a decoy.',
        'simple-fake': 'Only fake greetings with an old timestamp. No cutting.',
        'simple-fake-alt': 'Only fake greetings with a shifted number. No cutting.',
        'simple-fake-alt2': 'Only fake greetings of another look, with an old timestamp. No cutting.',
      },
    },
    advanced: {
      blockQuic: { label: 'Block QUIC', hint: 'Sites fall back to regular HTTPS, which the app handles better.' },
      otherDns: { label: 'Allow other DNS query types', hint: 'Technical: dns.allow_other_query_types. Off by default.' },
      logLevel: 'Log level',
      restartNeeded: 'Restart needed. The engine reads these settings when it starts.',
    },
    about: { app: 'App (UI)', engine: 'Engine (splitter)', bundled: 'Bundled programs', noAutoUpdate: 'The app makes no automatic network calls to check for updates.' },
    quitHint: 'Stops the engine and closes the app.',
  },
  help: {
    title: 'Help',
    howItWorks: 'How it works',
    howItWorksText: 'Press Start once. The app checks each site and picks one of three paths for it by itself. You do not need to set anything up.',
    /** Help rows about subscription addresses (Settings → Detour server → Add server). */
    subscriptions: {
      title: 'Subscriptions',
      rows: [
        { term: 'What it is', text: "A subscription is the https:// address your provider gives you for its whole server list. Paste it in Add server. The app adds the servers it can use and updates them without changing the one in use. Your servers stay if an update fails." },
        { term: 'Updates', text: 'Updates go straight to your provider, not through the detour, so your provider sees your real address. Turn Update automatically off to update only when you press Refresh.' },
        { term: 'Not supported', text: 'Encrypted Happ links (happ://crypt) and encrypted lists: ask your provider for the plain address. Settings, routing and fallback addresses that a provider sends are ignored. JSON and Clash lists, and servers that need XHTTP or mKCP, are skipped.' },
        { term: 'Removing', text: 'Servers of a subscription cannot be removed one by one. Remove the subscription; stop the app first if one of its servers is in use.' },
      ],
    },
    logs: 'Logs and diagnostics',
    recovery: 'If the internet stops working',
    setupDialog: 'Run these commands once in a terminal, then press Start again. The app never runs them itself.',
  },
  quit: { done: 'Obhod has quit.', openAgain: 'Open again' },
} as const;

/** Tray menu (docs/UI.md §9). */
export const tray = {
  status: { on: 'Obhod: On', off: 'Obhod: Off' },
  start: 'Start',
  stop: 'Stop',
  check: 'Check sites again',
  open: 'Open Obhod',
  quit: 'Quit',
} as const;

/** First run (docs/UI.md §6). Only the detour-server card on Home is built in the MVP. */
export const firstRun = {
  /** Home card while no server exists and the app is off. Start works without one. */
  detourTitle: 'Add a detour server',
  detour: 'You can start without one. Blocked sites stay unavailable until you add the server link from your provider.',
  /** Home card while the app is on without a server (snapshot.Tunnel is none). */
  runningTitle: 'Running without a detour server',
  running: 'Blocked sites stay unavailable until you add one.',
  /** A server is saved but none is active (a new server is never activated by itself). */
  pickTitle: 'Pick the server to use',
  pickText: 'A server is saved, but none is in use yet.',
  permissionWindows: 'When you press Start, Windows will ask for permission. This is needed to route your traffic.',
  permissionLinux: 'When you press Start, your system will ask for your password. This is needed to route your traffic.',
  startNow: 'Start now',
} as const;

/** Process names in the log viewer. */
export const processes = { splitter: 'splitter', 'sing-box': 'sing-box', desync: 'desync engine' } as const;
