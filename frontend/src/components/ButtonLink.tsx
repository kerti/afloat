import type { ComponentProps } from "react";
import { Link } from "react-router";
import { buttonVariants } from "@/components/ui/button";
import { cn } from "@/lib/utils";

// A full-width outline button that navigates, so it stays a link (#172 B-edit,
// ruled 2 Dec 2026): a past Period's way to its Budget, and to whatever joins it.
export function ButtonLink({ className, ...props }: ComponentProps<typeof Link>) {
  return (
    <Link className={cn(buttonVariants({ variant: "outline" }), "w-full", className)} {...props} />
  );
}
