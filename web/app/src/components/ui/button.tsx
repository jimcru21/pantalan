import type { ComponentProps } from "react";
import { Button as ButtonPrimitive } from "@ui-sdk/react/button";
import { buttonClass } from "@/components/form";
import { cn } from "@/lib/utils";

function Button({
  className,
  variant = "primary",
  ...props
}: ComponentProps<typeof ButtonPrimitive> & { variant?: keyof typeof buttonClass }) {
  return <ButtonPrimitive className={cn(buttonClass[variant], className)} {...props} />;
}

export { Button };
