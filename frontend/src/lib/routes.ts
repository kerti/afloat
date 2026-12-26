// Every path the app links or navigates to, in one place, so a renamed path is
// one edit and a mistyped link is a type error (docs/agents/ui-conventions.md;
// Balances frontend/src/lib/routes.ts, github.com/kerti/balances-v2). A
// component never writes a path literal; an ESLint rule enforces it.
export const routes = {
  home: "/",
  login: "/login",
  register: "/register",
  onboarding: "/onboarding",
  // An Invitation link is `/join#<token>`; the token stays in the fragment.
  join: "/join",
  settings: "/settings",
  // The Settings index's pages, one for each thing (#339). Each keeps the
  // Settings tab lit.
  settingsProfile: "/settings/profile",
  settingsSignIn: "/settings/sign-in",
  settingsMail: "/settings/mail",
  settingsHousehold: "/settings/household",
  settingsMembers: "/settings/members",
  settingsPockets: "/settings/pockets",
  settingsBackups: "/settings/backups",
  settingsOffsite: "/settings/offsite",
  budget: "/budget",
  // The Budget of a past Period, named by the `YYYY-MM` label the server listed.
  budgetPeriod: (label: string) => `/budget?${new URLSearchParams({ period: label })}`,
  expenses: "/expenses",
  capture: "/capture",
  uncategorisedExpenses: "/expenses?uncategorised=true",
  // The list filtered (#192): each key left out filters nothing.
  // `q` is the search text (#309); applying or clearing a filter keeps it.
  expensesFiltered: (f: { category?: string; pocket?: string; period?: string; q?: string }) => {
    const params = new URLSearchParams();
    if (f.category) params.set(expenseFilterParams.category, f.category);
    if (f.pocket) params.set(expenseFilterParams.pocket, f.pocket);
    if (f.period) params.set(expenseFilterParams.period, f.period);
    if (f.q) params.set(expenseFilterParams.q, f.q);
    return params.size > 0 ? `/expenses?${params}` : "/expenses";
  },
  recycleBin: "/expenses/recycle-bin",
  // The edit route's pattern, for <Route path>; `expense(id)` builds a link.
  expensePattern: "/expenses/:id",
  expense: (id: string) => `/expenses/${encodeURIComponent(id)}`,
} as const;

// Home's query parameter naming a past Period (#172).
export const periodParam = "period";

// The Expenses list's filter parameters (#192): a Category id, a Pocket id and
// a Period by its `year_month`, as the server listed it.
export const expenseFilterParams = {
  category: "category",
  pocket: "pocket",
  period: "period",
  q: "q",
} as const;

// Router state an Expense row carries from the uncategorised view, so the edit
// route's back link leads there rather than to the whole list.
export const fromUncategorised = { from: "uncategorised" } as const;

export function cameFromUncategorised(state: unknown): boolean {
  return (state as { from?: unknown } | null)?.from === fromUncategorised.from;
}
