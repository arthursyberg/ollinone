import * as React from "react";

import { cn } from "@/lib/utils";

function Card({ className, ...props }: React.ComponentProps<"div">) {
  return (
    <div
      data-slot="card"
      className={cn("rounded-3xl border-2 border-transparent bg-card text-card-foreground", className)}
      {...props}
    />
  );
}

export { Card };
