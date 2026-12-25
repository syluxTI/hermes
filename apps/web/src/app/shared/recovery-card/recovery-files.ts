const PDF_LINE = 22;

function pdfText(value: string): string {
  return value.replace(/\\/g, '\\\\').replace(/\(/g, '\\(').replace(/\)/g, '\\)');
}

function latin1(value: string): Uint8Array<ArrayBuffer> {
  const bytes = new Uint8Array(new ArrayBuffer(value.length));
  for (let i = 0; i < value.length; i++) {
    const code = value.charCodeAt(i);
    bytes[i] = code < 256 ? code : 63;
  }
  return bytes;
}

function issuedAt(): string {
  return new Date().toLocaleString('pt-BR');
}

export function recoveryPdf(email: string, codes: readonly string[]): Blob {
  const lines: string[] = [
    'BT /F1 18 Tf 56 760 Td (Hermes · Códigos de recuperação) Tj ET',
    `BT /F1 10 Tf 56 736 Td (${pdfText(email)}) Tj ET`,
    `BT /F1 10 Tf 56 720 Td (Emitidos em ${pdfText(issuedAt())}) Tj ET`,
    'BT /F1 10 Tf 56 700 Td (Cada código serve uma única vez. Esta lista não será exibida de novo.) Tj ET',
  ];

  let y = 660;
  codes.forEach((code, index) => {
    const label = String(index + 1).padStart(2, '0');
    lines.push(`BT /F2 14 Tf 56 ${y} Td (${label}   ${pdfText(code)}) Tj ET`);
    y -= PDF_LINE;
  });

  lines.push(
    `BT /F1 9 Tf 56 ${y - 18} Td (Guarde este arquivo fora do computador de trabalho. Sylux Technologies.) Tj ET`,
  );

  const content = lines.join('\n');
  const objects = [
    '<< /Type /Catalog /Pages 2 0 R >>',
    '<< /Type /Pages /Kids [3 0 R] /Count 1 >>',
    '<< /Type /Page /Parent 2 0 R /MediaBox [0 0 595 842] /Resources << /Font << /F1 5 0 R /F2 6 0 R >> >> /Contents 4 0 R >>',
    `<< /Length ${latin1(content).length} >>\nstream\n${content}\nendstream`,
    '<< /Type /Font /Subtype /Type1 /BaseFont /Helvetica /Encoding /WinAnsiEncoding >>',
    '<< /Type /Font /Subtype /Type1 /BaseFont /Courier-Bold /Encoding /WinAnsiEncoding >>',
  ];

  let pdf = '%PDF-1.4\n';
  const offsets: number[] = [];
  objects.forEach((body, index) => {
    offsets.push(latin1(pdf).length);
    pdf += `${index + 1} 0 obj\n${body}\nendobj\n`;
  });

  const xref = latin1(pdf).length;
  pdf += `xref\n0 ${objects.length + 1}\n0000000000 65535 f \n`;
  offsets.forEach((offset) => {
    pdf += `${String(offset).padStart(10, '0')} 00000 n \n`;
  });
  pdf += `trailer\n<< /Size ${objects.length + 1} /Root 1 0 R >>\nstartxref\n${xref}\n%%EOF\n`;

  return new Blob([latin1(pdf)], { type: 'application/pdf' });
}

function xmlText(value: string): string {
  return value
    .replace(/&/g, '&amp;')
    .replace(/</g, '&lt;')
    .replace(/>/g, '&gt;')
    .replace(/"/g, '&quot;');
}

export function recoveryXls(email: string, codes: readonly string[]): Blob {
  const rows = codes
    .map(
      (code, index) =>
        `<Row><Cell><Data ss:Type="Number">${index + 1}</Data></Cell><Cell ss:StyleID="mono"><Data ss:Type="String">${xmlText(code)}</Data></Cell><Cell><Data ss:Type="String">não usado</Data></Cell></Row>`,
    )
    .join('');

  const xml = `<?xml version="1.0" encoding="UTF-8"?>
<?mso-application progid="Excel.Sheet"?>
<Workbook xmlns="urn:schemas-microsoft-com:office:spreadsheet"
 xmlns:ss="urn:schemas-microsoft-com:office:spreadsheet">
 <Styles>
  <Style ss:ID="title"><Font ss:Bold="1" ss:Size="14"/></Style>
  <Style ss:ID="head"><Font ss:Bold="1"/></Style>
  <Style ss:ID="mono"><Font ss:FontName="Consolas" ss:Bold="1"/></Style>
 </Styles>
 <Worksheet ss:Name="Codigos de recuperacao">
  <Table>
   <Column ss:Width="40"/><Column ss:Width="120"/><Column ss:Width="90"/>
   <Row><Cell ss:StyleID="title"><Data ss:Type="String">Hermes · Códigos de recuperação</Data></Cell></Row>
   <Row><Cell><Data ss:Type="String">${xmlText(email)}</Data></Cell></Row>
   <Row><Cell><Data ss:Type="String">Emitidos em ${xmlText(issuedAt())}</Data></Cell></Row>
   <Row><Cell><Data ss:Type="String">Cada código serve uma única vez. Esta lista não será exibida de novo.</Data></Cell></Row>
   <Row/>
   <Row><Cell ss:StyleID="head"><Data ss:Type="String">#</Data></Cell><Cell ss:StyleID="head"><Data ss:Type="String">Código</Data></Cell><Cell ss:StyleID="head"><Data ss:Type="String">Situação</Data></Cell></Row>
   ${rows}
  </Table>
 </Worksheet>
</Workbook>`;

  return new Blob([xml], { type: 'application/vnd.ms-excel' });
}

export function downloadBlob(blob: Blob, filename: string): void {
  const url = URL.createObjectURL(blob);
  const link = document.createElement('a');
  link.href = url;
  link.download = filename;
  link.click();
  setTimeout(() => URL.revokeObjectURL(url), 10_000);
}
