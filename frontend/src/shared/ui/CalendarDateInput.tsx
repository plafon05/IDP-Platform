import { DatePicker, type DatePickerProps } from 'antd';
import dayjs from 'dayjs';
import customParseFormat from 'dayjs/plugin/customParseFormat';
import 'dayjs/locale/ru';

dayjs.extend(customParseFormat);

type Props = Omit<DatePickerProps, 'value' | 'onChange' | 'format'> & {
  value?: string;
  onChange?: (value: string) => void;
};

export function CalendarDateInput({ value, onChange, ...props }: Props) {
  const date = value ? dayjs(value, 'YYYY-MM-DD', true).locale('ru') : null;
  return <DatePicker {...props} value={date?.isValid() ? date : null} format="DD.MM.YYYY"
    placeholder="ДД.ММ.ГГГГ" onChange={selected => onChange?.(selected?.format('YYYY-MM-DD') ?? '')} />;
}
