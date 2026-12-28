import React from "react";
import { ChevronDown } from "lucide-react";
import { cn } from "@/lib/utils";

// Select is the app's one select: the browser's own control with a chevron
// drawn over it, so it looks the same everywhere. A leading mark, such as the
// selected repository's code host, sits inside the field before the value.
export function Select({ onChange, children, className, leading = null, ...props }) {
  return <span className={cn("select-field", leading && "select-field-leading", className)}>
    {leading && <span className="select-field-lead">{leading}</span>}
    <select className="field-control" onChange={event => onChange(event.target.value)} {...props}>{children}</select>
    <ChevronDown className="select-field-chevron size-4" aria-hidden="true" />
  </span>;
}
