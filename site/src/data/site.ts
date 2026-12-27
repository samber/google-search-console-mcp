/** Public origin of the website; canonical URLs and the sitemap derive from it. */
export const SITE_URL = 'https://google-search-console-mcp.samber.dev';

/** Product name, shown in titles, structured data and llms.txt. */
export const SITE_NAME = 'Google Search Console MCP';

/** One-sentence description of the service, reused by structured data and llms.txt. */
export const SITE_SUMMARY =
  'A remote MCP server that lets Claude and ChatGPT read your Google Search Console data, inspect URLs, and manage sitemaps and properties, with your consent.';

/** Connector URL users paste into Claude or ChatGPT: the MCP server's endpoint. */
export const MCP_URL = 'https://mcp.google-search-console-mcp.samber.dev/mcp';

/** Source repository of the open-source server. */
export const REPO_URL = 'https://github.com/samber/google-search-console-mcp';

/** Person who operates the hosted instance, named in the policy and the terms. */
export const OPERATOR_NAME = 'Samuel Berthe';

/** The operator's LinkedIn profile, linked from the operator's name in the footer. */
export const OPERATOR_LINKEDIN = 'https://www.linkedin.com/in/samuelberthe';

/** The operator's GitHub profile, the owner of the repository above. */
export const OPERATOR_GITHUB = 'https://github.com/samber';

/** Ko-fi page where visitors can chip in for hosting costs; linked from the header and the footer. */
export const DONATE_URL = 'https://ko-fi.com/samuelberthe';

/** Documentation in the repository, linked from llms.txt and structured data. */
export const SELF_HOSTING_URL = `${REPO_URL}/blob/main/docs/self-hosting.md`;
export const SECURITY_URL = `${REPO_URL}/blob/main/docs/security.md`;

/** Days of inactivity after which the server purges an account. Matches `inactivityWindow` in internal/jobs. */
export const INACTIVITY_DAYS = 180;

/** Public contact address for privacy and terms questions. */
export const OPERATOR_EMAIL = 'hello@samuel-berthe.fr';

/** Branding rule: "Google" is used descriptively only. This sentence appears in the footer and on the privacy page. */
export const NOT_AFFILIATED =
  'Google Search Console MCP is an independent open source project, not affiliated with or endorsed by Google.';

export type ToolGroup = 'measure' | 'index' | 'property';

export type Tool = {
  /** MCP tool name, exactly as registered in internal/tools; scripts/check-dist.mjs compares them. */
  name: string;
  /** What it does, in the user's words. */
  summary: string;
  group: ToolGroup;
};

export const TOOLS: readonly Tool[] = [
  {
    name: 'query_search_analytics',
    summary: 'Clicks, impressions, CTR and position by query, page, country, device or day, with filters.',
    group: 'measure',
  },
  {
    name: 'compare_search_analytics',
    summary: 'Compare two periods and list the queries or pages that gained or lost the most.',
    group: 'measure',
  },
  {
    name: 'find_query_overlaps',
    summary: 'Find the queries for which several pages of your site compete, in one request.',
    group: 'measure',
  },
  {
    name: 'inspect_urls',
    summary: 'See if Google indexed up to 20 pages, when it last read them and which canonical it chose.',
    group: 'index',
  },
  { name: 'list_sitemaps', summary: 'See your sitemaps, when Google read them and their errors.', group: 'index' },
  { name: 'submit_sitemaps', summary: 'Submit up to 10 sitemaps, or ask Google to read them again.', group: 'index' },
  { name: 'delete_sitemaps', summary: 'Remove up to 10 sitemaps from the report. The files stay online.', group: 'index' },
  { name: 'list_properties', summary: 'See your properties and your permission on each.', group: 'property' },
  {
    name: 'add_properties',
    summary: 'Add up to 10 properties. You still verify ownership yourself in Search Console.',
    group: 'property',
  },
  {
    name: 'delete_properties',
    summary: 'Remove up to 5 properties from your account. Your sites and their ranking do not change.',
    group: 'property',
  },
];

export const TOOL_GROUPS: readonly { group: ToolGroup; title: string }[] = [
  { group: 'measure', title: 'Measure your traffic' },
  { group: 'index', title: 'Check what Google indexed' },
  { group: 'property', title: 'Manage your properties' },
];

/**
 * What the server keeps, in plain words for non-technical visitors. Same facts as README
 * "What is stored" and the privacy policy, which give the technical detail.
 */
export const STORED: readonly string[] = [
  'Your Google account id and e-mail address',
  'A fingerprint of the pass your assistant uses, never the pass itself',
  'Which assistant apps connected, such as Claude or ChatGPT',
];

/** What the server never keeps. Mirrors README "What is stored" and the privacy policy. */
export const NEVER_STORED: readonly string[] = [
  'Your Search Console data: properties, queries, pages, clicks, sitemaps or any inspection result',
  'Tool inputs and outputs exchanged with your assistant',
  'Any token in clear',
  'Search Console data, tool arguments or results in logs at the default log level',
];

export type FaqEntry = {
  question: string;
  /** Plain text: the same string feeds the page, the FAQPage structured data and llms.txt. */
  answer: string;
};

/** Questions people ask before connecting. Every answer restates a fact from the README, the privacy policy or the code. */
export const FAQ: readonly FaqEntry[] = [
  {
    question: 'Can Claude access my Google Search Console?',
    answer:
      'Yes. Add the connector URL to Claude as a custom connector, sign in with Google and approve access. Claude can then read your search performance, inspect URLs, and manage your sitemaps and properties. You can revoke access at any time from your Google account.',
  },
  {
    question: 'Does it work with ChatGPT?',
    answer:
      'Yes. Turn on developer mode in ChatGPT, create an app with the same connector URL and sign in with Google. It works the same way as in Claude.',
  },
  {
    question: 'Is it free?',
    answer:
      'Yes. The hosted service is free, with no promise of availability, and the server is open source under the MIT license. You can also run your own copy.',
  },
  {
    question: 'Does it store my search data?',
    answer:
      'No. Every tool call reads or writes Google directly. The server keeps only what it needs to keep you signed in: your Google account id and e-mail address, your Google tokens (encrypted), and a fingerprint of the pass your assistant uses. Search Console data is never stored, and tool arguments or results are not logged at the default log level.',
  },
  {
    question: 'Can it ask Google to index a page?',
    answer:
      'No. Google gives no API for the "Request indexing" button of Search Console. The assistant can submit a sitemap and check later, with inspect_urls, whether Google indexed the page.',
  },
  {
    question: 'Can it change or remove my site?',
    answer:
      'It cannot change your site or its pages. It can remove a property from your Search Console account, or a sitemap from the report. Both tools are flagged as destructive, and you can add the property or the sitemap again; Google may then ask you to verify ownership again. Tools that only read are flagged as read-only.',
  },
  {
    question: 'Why is the data 2 or 3 days old?',
    answer:
      'Google finishes counting a day after 2 to 3 days. By default the assistant reads finished days only, so the numbers do not change later. You can ask for fresh data: Google may still correct it.',
  },
  {
    question: 'How do I disconnect and erase my data?',
    answer: `Revoke access at myaccount.google.com/permissions: the server deletes your data the next time your assistant uses the connector. You can also e-mail the operator at ${OPERATOR_EMAIL} to be disconnected. An account unused for ${INACTIVITY_DAYS} days is purged automatically.`,
  },
];

/** Date (YYYY-MM-DD) of the last change to the privacy policy or the terms. Update it with every edit of either page. */
export const LEGAL_UPDATED = '2026-12-27';
