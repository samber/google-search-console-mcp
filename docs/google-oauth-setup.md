# Create the Google OAuth app

`google-search-console-mcp` signs users in with Google and then reads and manages their Search Console account on their behalf, so it needs a Google Cloud project with the Search Console API enabled and an OAuth client of type **Web application**. This guide takes about 15 minutes. Google's console changes its layout from time to time: the menu names below are those of the Google Auth Platform at the time of writing.

You need:

- A Google account that can create a Google Cloud project.
- The public HTTPS address of your server (`--base-url`), for example `https://mcp.example.com`. For a local try-out, `http://localhost:8080` is accepted.
- For a public launch: a website with a privacy policy, on a domain you control (see [Website](self-hosting.md#website)).

## 1. Create the project

1. Open the [Google Cloud console](https://console.cloud.google.com).
2. In the project picker, choose **New project**, name it (for example `google-search-console-mcp`) and create it.
3. Select the new project. Every step below happens in it.

## 2. Enable the API

Open **APIs & Services > Library**, search for **Google Search Console API** and enable it. It covers properties, sitemaps, search performance and URL inspection.

A missing API shows up as a `403` from Google (`accessNotConfigured`) on the first tool call, not at sign-in.

## 3. Configure the consent screen (Google Auth Platform)

Open **Google Auth Platform** from the console menu. On a new project, click **Get started** and fill in the wizard (App information, Audience, Contact information), then complete each page below.

### Branding

- **App name**: what users see on Google's consent page. Do not use a name that suggests Google makes the app: the project name contains "Google Search Console" only as a description, and the website says it is not affiliated with Google. Check Google's branding guidelines and trademark policy before a public launch.
- **User support email**: shown to users.
- **App logo** (optional): the logo of the website, as a 120 by 120 pixel PNG. A logo triggers a brand review at verification time.
- **App domain**: home page, privacy policy and terms of service links. They must live on a domain you own, which you list under **Authorized domains** (for example `example.com`). The Go server renders none of these pages.
- **Developer contact information**: an address Google can write to.

### Audience

- **User type**:
  - **External**: any Google account can connect. Choose this for a public instance.
  - **Internal**: only accounts of your Google Workspace organization. No Google review is needed for any scope. Choose this for a company-only instance.
- **Publishing status**: a new External app starts in **Testing**. Only the accounts listed under **Test users** can connect, at most 100, and Google expires their grant 7 days after consent: each user has to reconnect every week. Add yourself and your testers with **Add users**.

### Data Access

Click **Add or remove scopes**, search or paste the scopes, and save. Add exactly these three:

| Scope                                                      | Used for                                                                             |
| ---------------------------------------------------------- | ------------------------------------------------------------------------------------ |
| `openid`                                                   | Identify the Google account.                                                         |
| `https://www.googleapis.com/auth/userinfo.email` (`email`) | Show and match the account's e-mail address.                                         |
| `https://www.googleapis.com/auth/webmasters`               | Read Search Console data, submit and delete sitemaps, and add and remove properties. |

If a scope does not appear in the picker, enable the API first (step 2), then reload. The console groups the scopes you add by class (non-sensitive, sensitive, restricted): note the class of `webmasters`, it decides what verification asks for in step 7. The server asks Google for these three scopes only (`google.Scopes`); a scope missing from **Data Access** makes Google refuse the sign-in with `invalid_scope`.

The server requires the Search Console scope: it refuses a sign-in where the user unticked it. Google also offers `webmasters.readonly`, which this server does not use: the four tools that change the account would fail with it.

## 4. Create the OAuth client

1. Open **Google Auth Platform > Clients** and click **Create client**.
2. **Application type**: **Web application**. Name it (for example `google-search-console-mcp`).
3. **Authorized JavaScript origins**: leave empty. The server redirects the browser, it runs no Google script.
4. **Authorized redirect URIs**: add `<base-url>/oauth/google/callback`, character for character, for example:
   - `https://mcp.example.com/oauth/google/callback`
   - for local use: `http://localhost:8080/oauth/google/callback`

   Google compares the URI exactly: scheme, host, port and path. No trailing slash, no wildcard.

5. Click **Create**. Copy the **client id** (`<number>-<hash>.apps.googleusercontent.com`) and the **client secret**. Store the secret at once in your secret manager: Google may not show it again, and you would have to add a new one.

## 5. Give the credentials to the server

```sh
export GOOGLE_CLIENT_SECRET="<client secret>"      # environment only, never a flag
export ENCRYPTION_KEYS="$(google-search-console-mcp genkey)"  # keeps the Google tokens encrypted at rest

google-search-console-mcp serve \
  --base-url https://mcp.example.com \
  --site-url https://example.com \
  --google-client-id "<number>-<hash>.apps.googleusercontent.com"
```

`GOOGLE_CLIENT_ID` works instead of the flag. The full list of settings is in [Self-hosting](self-hosting.md#configuration). Keep `ENCRYPTION_KEYS` safe: losing it forces every user to reconnect.

On Clever Cloud or any platform with environment variables, set `GOOGLE_CLIENT_ID`, `GOOGLE_CLIENT_SECRET`, `ENCRYPTION_KEYS`, `BASE_URL` and `SITE_URL`.

## 6. Test the sign-in

1. Make sure your Google account is under **Test users** (step 3, Audience).
2. Add `<base-url>/mcp` to Claude as a custom connector and click **Connect**.
3. Google shows an "unverified app" warning while the app is in Testing: choose **Continue**.
4. The consent page lists the Search Console permission. Keep it ticked.
5. After consent, ask the assistant: "List my Search Console properties".

## 7. Publish and verify (public instance)

Testing mode caps you at 100 users and weekly reconnections. To lift both limits:

1. In **Audience**, click **Publish app** (status **In production**).
2. Open **Verification Center** and submit the app. Google generally asks for:
   - the home page and a privacy policy on a domain verified in Google Search Console, which state what is read and that Search Console data is not stored;
   - a justification for each sensitive scope;
   - a demo video that shows the OAuth consent flow and each scope in use.
3. Until verified, users see the unverified app warning and the 100 user cap applies.

## Troubleshooting

| Symptom                                                                | Cause and fix                                                                                                                            |
| ---------------------------------------------------------------------- | ---------------------------------------------------------------------------------------------------------------------------------------- |
| `redirect_uri_mismatch` on Google's page                               | The redirect URI of the client differs from `<base-url>/oauth/google/callback`. Fix it in **Clients** and wait a few minutes.            |
| `Error 403: access_denied`, "has not completed verification"           | The account is not under **Test users** while the app is in Testing. Add it, or publish the app.                                         |
| `invalid_client`, `unauthorized_client`                                | Wrong client id or secret in the server's environment. Check `GOOGLE_CLIENT_ID` and `GOOGLE_CLIENT_SECRET`, then restart.                |
| `invalid_scope`                                                        | A scope is missing from **Data Access**, or its API is not enabled. Redo steps 2 and 3.                                                  |
| The server's "Access declined" page, Search Console permission missing | The user unticked the box. The page has a button to authorize again; the box must stay ticked.                                           |
| Tool answers `403` from Google (`accessNotConfigured`)                 | The Search Console API is not enabled in the project. Redo step 2.                                                                       |
| Users must reconnect every 7 days                                      | Testing mode. Publish the app (step 7).                                                                                                  |
| An added property has no data                                          | It is not verified. Prove ownership in [Search Console](https://search.google.com/search-console), then wait for Google to collect data. |

## Rotating the client secret

In **Clients**, open the client and add a second secret. Set it in `GOOGLE_CLIENT_SECRET`, restart the server, check that a new connection works, then disable and delete the old secret.
