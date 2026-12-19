import { useState, type ReactNode } from 'react';
import { Button } from 'antd';
import { useInfiniteQuery } from '@tanstack/react-query';
import type { Request } from './api';

export const testPath = '/talent/tests';
export type Page<T> = {items:T[];page:number;page_size:number;total:number};

export type Question = {
  prompt: string; section?: string; kind: 'single' | 'multiple' | 'scale' | 'open';
  required: boolean; points: number; options?: string[]; correct?: number[]; competency_ids?: string[];
};
export type TestVersion = {
  id: string; owner_id: string; test_version_id: string; version: number; revision: number; title: string; form: Question[]; published: boolean;
  instructions: string; topics: string[]; competency_ids: string[]; profile_ids: string[]; difficulty: string; author_name?: string;
};
export function useTestPicker(request: Request, enabled: boolean) {
  const [search,setSearch] = useState('');
  const query = useInfiniteQuery({
    queryKey:['tests','select',search], enabled, initialPageParam:1,
    queryFn:({pageParam})=>request<Page<TestVersion>>(testPath+'?page='+pageParam+'&q='+encodeURIComponent(search)),
    getNextPageParam:page=>page.page*page.page_size < page.total ? page.page+1 : undefined,
  });
  const options = query.data?.pages.flatMap(page=>page.items).map(row=>({value:row.test_version_id,label:row.title+' · версия '+row.version}));
  return {
    error:query.error,
    props:{
      options, showSearch:true, filterOption:false as const, onSearch:setSearch, loading:query.isFetching,
      popupRender:(menu:ReactNode)=><>{menu}{query.hasNextPage && <Button type="link" onMouseDown={event=>event.preventDefault()} onClick={()=>void query.fetchNextPage()}>Показать ещё тесты</Button>}</>,
    },
  };
}
