import { Link, useParams } from "react-router-dom";
import { useQuery } from "@tanstack/react-query";
import { useTranslation } from "react-i18next";
import { ArrowLeft } from "lucide-react";
import { printersApi } from "./api";
import { brandLabel } from "./constants";
import { Spinner } from "../../components/ui";

export function PrinterDetailPage() {
  const { t } = useTranslation("printers");
  const { wsId = "", printerId = "" } = useParams<{ wsId: string; printerId: string }>();

  const printerQuery = useQuery({
    queryKey: ["printer", wsId, printerId],
    queryFn: () => printersApi.get(wsId, printerId),
    enabled: Boolean(wsId && printerId),
  });

  if (printerQuery.isLoading) {
    return (
      <div className="p-12 flex justify-center">
        <Spinner size="lg" label={t("detail.loading")} />
      </div>
    );
  }

  const printer = printerQuery.data;
  if (!printer) {
    return (
      <div className="p-8 max-w-4xl mx-auto space-y-4">
        <Link to={`/w/${wsId}/printers`} className="inline-flex items-center gap-1.5 text-13 text-secondary hover:text-primary">
          <ArrowLeft className="h-4 w-4" />
          {t("detail.backToFleet")}
        </Link>
        <p className="text-14 text-danger-primary">{t("detail.notFound")}</p>
      </div>
    );
  }

  return (
    <div className="p-5 lg:p-6 max-w-7xl mx-auto space-y-4">
      <Link to={`/w/${wsId}/printers`} className="inline-flex items-center gap-1 text-12 text-tertiary hover:text-primary">
        <ArrowLeft className="h-3.5 w-3.5" />
        {t("detail.backToFleet")}
      </Link>
      <h1 className="text-20 font-semibold text-primary">
        {printer.name} · {brandLabel(printer.brand)}
      </h1>
    </div>
  );
}
