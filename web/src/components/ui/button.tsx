import { Slot } from "@radix-ui/react-slot";
import { cva, type VariantProps } from "class-variance-authority";
import * as React from "react";

import { cn } from "@/lib/utils";

const buttonVariants = cva(
  "inline-flex max-w-full shrink-0 cursor-pointer items-center justify-center gap-2 rounded-full text-center leading-tight [overflow-wrap:anywhere] font-display font-semibold transition-[color,background-color,box-shadow,opacity] disabled:pointer-events-none disabled:opacity-60 [&_svg]:pointer-events-none [&_svg]:shrink-0 [&_svg:not([class*='size-'])]:size-5",
  {
    variants: {
      variant: {
        default: "bg-primary text-primary-foreground hover:bg-primary-hover",
        secondary: "bg-secondary text-secondary-foreground hover:bg-secondary-hover",
        outline: "border-2 border-input text-foreground hover:bg-secondary",
        ghost: " text-foreground hover:bg-secondary",
        link: "text-link underline-offset-4 hover:underline",
        destructive: "bg-attention text-attention-foreground hover:bg-attention-hover",
        // On an orange card, and on a white one.
        onAttention: "bg-attention-foreground text-white hover:bg-attention-foreground/85 focus-visible:outline-attention-foreground",
        onAttentionOutline:
          "border-2 border-attention-foreground text-attention-foreground hover:bg-attention-foreground/10 focus-visible:outline-attention-foreground",
        onPrimary: "bg-primary-foreground text-primary hover:bg-primary-foreground/90",
      },
      size: {
        default: "min-h-11 px-5 py-1.5 text-[15px]",
        sm: "min-h-9 px-4 py-1 text-sm",
        lg: "min-h-14 px-8 py-2 text-lg",
        icon: "size-11",
      },
    },
    defaultVariants: { variant: "default", size: "default" },
  },
);

function Button({
  className,
  variant,
  size,
  asChild = false,
  ...props
}: React.ComponentProps<"button"> & VariantProps<typeof buttonVariants> & { asChild?: boolean }) {
  const Comp = asChild ? Slot : "button";
  return <Comp data-slot="button" className={cn(buttonVariants({ variant, size, className }))} {...props} />;
}

export { Button, buttonVariants };
